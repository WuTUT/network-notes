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
	var wg sync.WaitGroup
	readLoop := func(c *lab03_conn.Conn, counter *atomic.Int32) {
		defer wg.Done()
		for i := 0; i < totalMsgs; i++ {
			if _, _, err := c.ReadMessage(); err != nil {
				return
			}
			counter.Add(1)
		}
	}
	wg.Add(2)
	go readLoop(cliA, &gotA)
	go readLoop(cliB, &gotB)

	start := time.Now()
	for i := 0; i < totalMsgs; i++ {
		hub.Broadcast("quotes", lab04_concurrency.Message{
			Opcode:  lab01_framing.OpText,
			Payload: []byte(fmt.Sprintf("tick-%d", i)),
		})
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("Broadcast blocked for %v; slow consumer must not stall fan-out", elapsed)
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
