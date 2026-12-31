package lab07_hub

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"network-labs/websocket/lab01_framing"
	"network-labs/websocket/lab03_conn"
	"network-labs/websocket/lab04_concurrency"
)

func newConnPair(t *testing.T) (cli *lab03_conn.Conn, srv *lab03_conn.Conn) {
	t.Helper()
	c1, c2 := net.Pipe()
	t.Cleanup(func() {
		_ = c1.Close()
		_ = c2.Close()
	})
	cli, err := lab03_conn.NewConn(c1, lab03_conn.ConnConfig{Role: lab01_framing.RoleClient})
	if err != nil {
		t.Fatalf("NewConn client: %v", err)
	}
	srv, err = lab03_conn.NewConn(c2, lab03_conn.ConnConfig{Role: lab01_framing.RoleServer})
	if err != nil {
		t.Fatalf("NewConn server: %v", err)
	}
	return cli, srv
}

// ---------- Level 3: 多房间扇出 + 慢消费者自动摘除隔离 ----------

func TestHub_RoomBroadcastAndSlowConsumerEviction(t *testing.T) {
	hub := NewHub(HubConfig{SendQueueSize: 4})

	cliA, srvA := newConnPair(t)
	cliB, srvB := newConnPair(t)
	_, srvSlow := newConnPair(t) // 对端 cliSlow 故意不读任何消息！

	if _, err := hub.Register("A", srvA); err != nil {
		t.Fatalf("Register A: %v", err)
	}
	if _, err := hub.Register("B", srvB); err != nil {
		t.Fatalf("Register B: %v", err)
	}
	slowPeer, err := hub.Register("SLOW", srvSlow)
	if err != nil {
		t.Fatalf("Register SLOW: %v", err)
	}

	for _, id := range []string{"A", "B", "SLOW"} {
		if err := hub.Join(id, "quotes"); err != nil {
			t.Fatalf("Join %s: %v", id, err)
		}
	}

	const totalMsgs = 20
	var gotA, gotB atomic.Int32
	ackA := make(chan struct{}, totalMsgs)
	ackB := make(chan struct{}, totalMsgs)
	var wg sync.WaitGroup
	readLoop := func(c *lab03_conn.Conn, counter *atomic.Int32, ack chan<- struct{}) {
		defer wg.Done()
		for i := 0; i < totalMsgs; i++ {
			if _, _, err := c.ReadMessage(); err != nil {
				return
			}
			counter.Add(1)
			ack <- struct{}{}
		}
	}
	wg.Add(2)
	go readLoop(cliA, &gotA, ackA)
	go readLoop(cliB, &gotB, ackB)

	for i := 0; i < totalMsgs; i++ {
		callStart := time.Now()
		hub.Broadcast("quotes", lab04_concurrency.Message{
			Opcode:  lab01_framing.OpText,
			Payload: []byte(fmt.Sprintf("tick-%d", i)),
		})
		if elapsed := time.Since(callStart); elapsed > 500*time.Millisecond {
			t.Fatalf("Broadcast[%d] blocked for %v; slow consumer must not stall fan-out", i, elapsed)
		}
		// 等健康客户端 A、B 消费完当前消息再发下一条，避免 tight loop 把 SendQueueSize=4 的健康队列误灌爆
		for _, ch := range []<-chan struct{}{ackA, ackB} {
			select {
			case <-ch:
			case <-time.After(2 * time.Second):
				t.Fatalf("healthy clients stalled at tick %d: gotA=%d gotB=%d", i, gotA.Load(), gotB.Load())
			}
		}
	}

	// 健康客户端 A、B 必须全部收到 20 条
	doneRead := make(chan struct{})
	go func() { wg.Wait(); close(doneRead) }()
	select {
	case <-doneRead:
	case <-time.After(3 * time.Second):
		t.Fatalf("healthy clients stalled: gotA=%d gotB=%d", gotA.Load(), gotB.Load())
	}
	if gotA.Load() != totalMsgs || gotB.Load() != totalMsgs {
		t.Fatalf("gotA=%d gotB=%d, want both %d", gotA.Load(), gotB.Load(), totalMsgs)
	}

	// 慢消费者 SLOW 必须已被自动踢出且协程干净退出
	select {
	case <-slowPeer.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("evicted slow peer did not close cleanly")
	}

	st := hub.Stats()
	if st.EvictedSlow < 1 {
		t.Fatalf("Stats.EvictedSlow = %d, want >= 1", st.EvictedSlow)
	}

	// 清理剩余健康客户端
	hub.Leave("A", "quotes")
	hub.Leave("B", "quotes")
	if hub.Stats().Rooms != 0 {
		t.Fatalf("empty room leaked: Stats.Rooms = %d, want 0", hub.Stats().Rooms)
	}
	_ = hub.Drain(context.Background())
}

// ---------- Level 3: 优雅停服 Drain（拒新连接 + 批量发 Close 1001） ----------

func TestHub_GracefulDrainClosesAllWith1001(t *testing.T) {
	hub := NewHub(HubConfig{MaxClients: 10})

	const n = 5
	clients := make([]*lab03_conn.Conn, n)
	closeCodes := make(chan lab03_conn.CloseCode, n)

	for i := 0; i < n; i++ {
		cli, srv := newConnPair(t)
		clients[i] = cli
		id := fmt.Sprintf("c-%d", i)
		if _, err := hub.Register(id, srv); err != nil {
			t.Fatalf("Register %s: %v", id, err)
		}
		go func(c *lab03_conn.Conn) {
			_, _, err := c.ReadMessage()
			var ce *lab03_conn.CloseError
			if errors.As(err, &ce) {
				closeCodes <- ce.Code
			}
		}(cli)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := hub.Drain(ctx); err != nil {
		t.Fatalf("Drain failed: %v", err)
	}

	// Drain 后拒绝新注册
	_, extraSrv := newConnPair(t)
	if _, err := hub.Register("latecomer", extraSrv); !errors.Is(err, ErrHubDraining) {
		t.Fatalf("Register after Drain = %v, want ErrHubDraining", err)
	}

	// 全部客户端均应收到 CloseGoingAway (1001)
	for i := 0; i < n; i++ {
		select {
		case code := <-closeCodes:
			if code != lab03_conn.CloseGoingAway {
				t.Fatalf("client close code = %d, want 1001 (CloseGoingAway)", code)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("only %d/%d clients received Close(1001)", i, n)
		}
	}
}

// ---------- Level 3+: 边界条件、多房间生命周期与并发不变量 ----------

func TestHub_EdgeCasesAndLifecycleInvariants(t *testing.T) {
	t.Run("UnregisterLastMemberCleansEmptyRoomAndRejoinWorks", func(t *testing.T) {
		hub := NewHub(HubConfig{})
		_, srv1 := newConnPair(t)
		if _, err := hub.Register("A", srv1); err != nil {
			t.Fatalf("Register A: %v", err)
		}
		if err := hub.Join("A", "room1"); err != nil {
			t.Fatalf("Join A room1: %v", err)
		}

		// 注销房间唯一成员后，空房间必须被 delete（不能只置 nil）
		hub.Unregister("A")
		if st := hub.Stats(); st.Clients != 0 || st.Rooms != 0 {
			t.Fatalf("after Unregister last member: stats = %+v, want Clients=0 Rooms=0", st)
		}

		// 再次有人加入同名房间不得因 nil map 而 panic
		_, srv2 := newConnPair(t)
		if _, err := hub.Register("B", srv2); err != nil {
			t.Fatalf("Register B: %v", err)
		}
		if err := hub.Join("B", "room1"); err != nil {
			t.Fatalf("Join B room1 after empty cleanup: %v", err)
		}
		if st := hub.Stats(); st.Clients != 1 || st.Rooms != 1 {
			t.Fatalf("after B rejoined room1: stats = %+v, want Clients=1 Rooms=1", st)
		}
		_ = hub.Drain(context.Background())
	})

	t.Run("MultiRoomLeaveAndRejoinAndUnregister", func(t *testing.T) {
		hub := NewHub(HubConfig{})
		_, srvA := newConnPair(t)
		if _, err := hub.Register("A", srvA); err != nil {
			t.Fatalf("Register A: %v", err)
		}
		if err := hub.Join("A", "r1"); err != nil {
			t.Fatalf("Join r1: %v", err)
		}
		if err := hub.Join("A", "r2"); err != nil {
			t.Fatalf("Join r2: %v", err)
		}

		// 退出 r1 不得破坏 A 在 r2 的成员关系，也不得导致 A 无法再加入 r3
		hub.Leave("A", "r1")
		if st := hub.Stats(); st.Rooms != 1 {
			t.Fatalf("after Leave r1: Rooms = %d, want 1", st.Rooms)
		}
		if err := hub.Join("A", "r3"); err != nil {
			t.Fatalf("Join r3 after Leave r1: %v", err)
		}
		if st := hub.Stats(); st.Rooms != 2 {
			t.Fatalf("after Join r3: Rooms = %d, want 2", st.Rooms)
		}

		// Unregister 后 r2 和 r3 都必须被清空，后续广播 r2 不得 panic 且返回 0
		hub.Unregister("A")
		if st := hub.Stats(); st.Clients != 0 || st.Rooms != 0 {
			t.Fatalf("after Unregister A: stats = %+v, want Clients=0 Rooms=0", st)
		}
		if sent := hub.Broadcast("r2", lab04_concurrency.Message{Opcode: lab01_framing.OpText, Payload: []byte("hi")}); sent != 0 {
			t.Fatalf("Broadcast to empty r2 = %d, want 0", sent)
		}
		_ = hub.Drain(context.Background())
	})

	t.Run("MaxClientsDuplicateAndUnknownJoin", func(t *testing.T) {
		hub := NewHub(HubConfig{MaxClients: 2})
		_, srv1 := newConnPair(t)
		_, srv2 := newConnPair(t)
		_, srv3 := newConnPair(t)

		if err := hub.Join("ghost", "r1"); !errors.Is(err, ErrClientNotFound) {
			t.Fatalf("Join unknown = %v, want ErrClientNotFound", err)
		}
		if _, err := hub.Register("c1", srv1); err != nil {
			t.Fatalf("Register c1: %v", err)
		}
		if _, err := hub.Register("c1", srv2); !errors.Is(err, ErrDuplicateClient) {
			t.Fatalf("Register duplicate c1 = %v, want ErrDuplicateClient", err)
		}
		if _, err := hub.Register("c2", srv2); err != nil {
			t.Fatalf("Register c2: %v", err)
		}
		if _, err := hub.Register("c3", srv3); !errors.Is(err, ErrMaxClientsReached) {
			t.Fatalf("Register over MaxClients = %v, want ErrMaxClientsReached", err)
		}

		// 幂等 Unregister / Leave 不得 panic
		hub.Leave("ghost", "no-room")
		hub.Unregister("ghost")
		hub.Unregister("c1")
		hub.Unregister("c1")
		_ = hub.Drain(context.Background())
	})

	t.Run("StaleOnCloseDoesNotDeleteReconnectedClient", func(t *testing.T) {
		hub := NewHub(HubConfig{})
		_, srvOld := newConnPair(t)
		peerOld, err := hub.Register("A", srvOld)
		if err != nil {
			t.Fatalf("Register old A: %v", err)
		}

		// 先手动注销旧连接，再用相同 clientID 立刻重连注册新连接
		hub.Unregister("A")
		_, srvNew := newConnPair(t)
		if _, err := hub.Register("A", srvNew); err != nil {
			t.Fatalf("Register new A: %v", err)
		}

		// 旧连接此时才关闭并触发 OnClose -> 绝不能误删刚重连上来的新 A！
		peerOld.Close(lab03_conn.CloseNormalClosure, "old conn bye")
		select {
		case <-peerOld.Done():
		case <-time.After(2 * time.Second):
			t.Fatal("peerOld did not finish closing")
		}

		if st := hub.Stats(); st.Clients != 1 {
			t.Fatalf("stale OnClose deleted reconnected client! Clients = %d, want 1", st.Clients)
		}
		_ = hub.Drain(context.Background())
	})
}

// ---------- Level 1: 指数退避 + Jitter 抖动防惊群 ----------

func TestBackoff_ExponentialCapAndJitter(t *testing.T) {
	// 1. 确定性无抖动验证：100ms -> 200ms -> 400ms -> 500ms(cap) -> false(maxAttempts)
	b := NewBackoff(ReconnectConfig{
		BaseDelay:   100 * time.Millisecond,
		MaxDelay:    500 * time.Millisecond,
		Multiplier:  2.0,
		JitterRatio: 0,
		MaxAttempts: 4,
	}, func() float64 { return 0.5 })

	want := []time.Duration{100 * time.Millisecond, 200 * time.Millisecond, 400 * time.Millisecond, 500 * time.Millisecond}
	for i, w := range want {
		d, ok := b.Next()
		if !ok || d != w {
			t.Fatalf("attempt %d: got (%v, %v), want (%v, true)", i, d, ok, w)
		}
	}
	if _, ok := b.Next(); ok {
		t.Fatal("expected Next() == false after MaxAttempts")
	}

	b.Reset()
	if d, ok := b.Next(); !ok || d != 100*time.Millisecond {
		t.Fatalf("after Reset: got (%v, %v), want (100ms, true)", d, ok)
	}

	// 2. 带 ±20% Jitter 验证：不同随机值落在 [80ms, 120ms] 区间内且不相同（打散惊群）
	vals := []float64{0.0, 0.5, 0.99}
	idx := 0
	bj := NewBackoff(ReconnectConfig{
		BaseDelay:   100 * time.Millisecond,
		MaxDelay:    time.Second,
		Multiplier:  2.0,
		JitterRatio: 0.2,
	}, func() float64 {
		v := vals[idx]
		idx++
		return v
	})

	d0, _ := bj.Next() // rng=0.0 -> 80ms
	bj.Reset()
	d1, _ := bj.Next() // rng=0.5 -> 100ms
	bj.Reset()
	d2, _ := bj.Next() // rng=0.99 -> ~120ms

	if d0 < 79*time.Millisecond || d0 > 81*time.Millisecond {
		t.Fatalf("d0 = %v, want ~80ms", d0)
	}
	if d1 != 100*time.Millisecond {
		t.Fatalf("d1 = %v, want 100ms", d1)
	}
	if d2 < 118*time.Millisecond || d2 > 121*time.Millisecond {
		t.Fatalf("d2 = %v, want ~120ms", d2)
	}
}
