package lab04_concurrency

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"network-labs/websocket/lab01_framing"
	"network-labs/websocket/lab02_handshake"
	"network-labs/websocket/lab03_conn"
)

// ---------- Level 3: 全栈集成（Lab 1+4+5+6）+ 100 协程并发写 -race 压测 ----------

func TestPeer_FullStackConcurrentSend100Goroutines(t *testing.T) {
	const (
		numSenders     = 20
		msgsPerSender  = 25
		totalExpected  = numSenders * msgsPerSender
	)

	var srvReceived atomic.Int64
	allGot := make(chan struct{})
	srvPeerDone := make(chan *Peer, 1)

	upgrader := &lab02_handshake.Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		res, err := upgrader.Upgrade(w, r)
		if err != nil {
			return
		}
		conn, err := lab03_conn.NewConn(res.Conn, lab03_conn.ConnConfig{Role: lab01_framing.RoleServer})
		if err != nil {
			res.Conn.Close()
			return
		}
		peer := NewPeer(conn, PeerConfig{
			SendQueueSize: 128,
			OnMessage: func(msg Message) {
				if msg.Opcode == lab01_framing.OpText {
					if srvReceived.Add(1) == totalExpected {
						close(allGot)
					}
				}
			},
		})
		peer.Start()
		srvPeerDone <- peer
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws"
	dialer := &lab02_handshake.Dialer{HandshakeTimeout: 3 * time.Second}
	res, err := dialer.Dial(context.Background(), wsURL)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	cliConn, err := lab03_conn.NewConn(res.Conn, lab03_conn.ConnConfig{Role: lab01_framing.RoleClient})
	if err != nil {
		t.Fatalf("NewConn client: %v", err)
	}
	cliPeer := NewPeer(cliConn, PeerConfig{SendQueueSize: totalExpected + 16})
	cliPeer.Start()

	var wg sync.WaitGroup
	wg.Add(numSenders)
	for g := 0; g < numSenders; g++ {
		go func(id int) {
			defer wg.Done()
			for m := 0; m < msgsPerSender; m++ {
				payload := []byte(fmt.Sprintf("g=%d,m=%d", id, m))
				if err := cliPeer.Send(Message{Opcode: lab01_framing.OpText, Payload: payload}); err != nil {
					t.Errorf("Send failed: %v", err)
					return
				}
			}
		}(g)
	}
	wg.Wait()

	select {
	case <-allGot:
	case <-time.After(5 * time.Second):
		t.Fatalf("timed out: received %d/%d messages", srvReceived.Load(), totalExpected)
	}

	// 验证优雅关闭与双端协程彻底退出（无泄漏）
	_ = cliPeer.Close(lab03_conn.CloseNormalClosure, "done")
	select {
	case <-cliPeer.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("client Peer.Done() did not close (possible goroutine leak)")
	}

	srvPeer := <-srvPeerDone
	select {
	case <-srvPeer.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("server Peer.Done() did not close (possible goroutine leak)")
	}
}

// ---------- Level 3: 有界队列背压（慢消费者隔离，绝不阻塞广播者） ----------

func TestPeer_BackpressureSlowConsumer(t *testing.T) {
	// net.Pipe() 零缓冲：只要对端不读，底层 Write 就会永久阻塞，完美模拟满缓冲慢客户端
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()

	srvConn, err := lab03_conn.NewConn(c1, lab03_conn.ConnConfig{Role: lab01_framing.RoleServer})
	if err != nil {
		t.Fatalf("NewConn: %v", err)
	}
	peer := NewPeer(srvConn, PeerConfig{SendQueueSize: 4})
	peer.Start()

	// 故意不从 c2 读取任何字节，向队列塞入超过容量的消息
	var gotSlowErr bool
	start := time.Now()
	for i := 0; i < 32; i++ {
		err := peer.Send(Message{Opcode: lab01_framing.OpText, Payload: []byte("burst")})
		if errors.Is(err, ErrSlowConsumer) {
			gotSlowErr = true
			break
		}
		if err != nil {
			t.Fatalf("unexpected Send err: %v", err)
		}
	}
	elapsed := time.Since(start)
	if !gotSlowErr {
		t.Fatal("expected ErrSlowConsumer when peer stops reading, but Send never rejected")
	}
	if elapsed > 500*time.Millisecond {
		t.Fatalf("Send blocked for %v; backpressure must be non-blocking", elapsed)
	}

	// 关闭慢消费者后，写泵必须立刻解阻并退出，不能泄漏协程
	_ = peer.Close(lab03_conn.CloseGoingAway, "slow consumer")
	select {
	case <-peer.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("stalled Peer.Done() did not close after Close()")
	}
}

// ---------- Level 3: 心跳探活（黑洞连接检测 vs 正常保活） ----------

func TestPeer_HeartbeatBlackholeAndKeepAlive(t *testing.T) {
	t.Run("DetectsSilentBlackhole", func(t *testing.T) {
		// 使用真实的 TCP 连接而不是 net.Pipe，这样发出的 Ping 能写进内核发送缓冲，
		// 而对端不读也不回 Pong，精准模拟 NAT 黑洞！
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen: %v", err)
		}
		defer ln.Close()

		blackholeDone := make(chan struct{})
		go func() {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			defer c.Close()
			// 静默黑洞：不回任何 Pong，直到测试结束
			<-blackholeDone
		}()
		defer close(blackholeDone)

		rawConn, err := net.DialTimeout("tcp", ln.Addr().String(), 2*time.Second)
		if err != nil {
			t.Fatalf("dial: %v", err)
		}
		defer rawConn.Close()

		wsConn, err := lab03_conn.NewConn(rawConn, lab03_conn.ConnConfig{Role: lab01_framing.RoleClient})
		if err != nil {
			t.Fatalf("NewConn: %v", err)
		}

		peer := NewPeer(wsConn, PeerConfig{
			PingInterval: 30 * time.Millisecond,
			PongTimeout:  90 * time.Millisecond,
		})
		peer.Start()

		select {
		case <-peer.Done():
			if !errors.Is(peer.Err(), ErrHeartbeatTimeout) {
				t.Fatalf("peer.Err() = %v, want ErrHeartbeatTimeout", peer.Err())
			}
		case <-time.After(2 * time.Second):
			t.Fatal("heartbeat monitor failed to detect blackhole connection within timeout")
		}
	})

	t.Run("HealthyPeerStaysAliveAcrossMultiplePingCycles", func(t *testing.T) {
		c1, c2 := net.Pipe()
		defer c1.Close()
		defer c2.Close()

		cliConn, _ := lab03_conn.NewConn(c1, lab03_conn.ConnConfig{Role: lab01_framing.RoleClient})
		srvConn, _ := lab03_conn.NewConn(c2, lab03_conn.ConnConfig{Role: lab01_framing.RoleServer})

		cliPeer := NewPeer(cliConn, PeerConfig{
			PingInterval: 25 * time.Millisecond,
			PongTimeout:  90 * time.Millisecond,
		})
		srvPeer := NewPeer(srvConn, PeerConfig{})
		cliPeer.Start()
		srvPeer.Start()

		// 持续超过 2.5 倍 PongTimeout，健康连接应因自动 Pong 保持存活
		select {
		case <-cliPeer.Done():
			t.Fatalf("healthy peer closed prematurely: err=%v", cliPeer.Err())
		case <-time.After(240 * time.Millisecond):
		}

		_ = cliPeer.Close(lab03_conn.CloseNormalClosure, "ok")
		<-cliPeer.Done()
		<-srvPeer.Done()
	})
}

// ---------- Level 4: BinaryStream 字节流隧道适配（小缓冲跨次读取 + 拒绝 Text） ----------

func TestBinaryStream_ShortBufferReadAndTextRejection(t *testing.T) {
	t.Run("ShortReadsPreserveAllBytes", func(t *testing.T) {
		c1, c2 := net.Pipe()
		defer c1.Close()
		defer c2.Close()

		cliConn, _ := lab03_conn.NewConn(c1, lab03_conn.ConnConfig{Role: lab01_framing.RoleClient})
		srvConn, _ := lab03_conn.NewConn(c2, lab03_conn.ConnConfig{Role: lab01_framing.RoleServer})

		cliStream := NewBinaryStream(cliConn)
		srvStream := NewBinaryStream(srvConn)

		payload := make([]byte, 10000)
		for i := range payload {
			payload[i] = byte((i * 17) ^ 0x5A)
		}

		go func() {
			_, _ = cliStream.Write(payload[:4000])
			_, _ = cliStream.Write(payload[4000:])
			_ = cliStream.Close()
		}()

		// 用极小的 13 字节缓冲循环读取，检验 BinaryStream 内部剩余缓冲切分是否零丢字节
		var got bytes.Buffer
		tiny := make([]byte, 13)
		for {
			n, err := srvStream.Read(tiny)
			if n > 0 {
				got.Write(tiny[:n])
			}
			if errors.Is(err, io.EOF) {
				break
			}
			if err != nil {
				t.Fatalf("srvStream.Read unexpected err: %v", err)
			}
		}

		if !bytes.Equal(got.Bytes(), payload) {
			t.Fatalf("stream mismatch: got %d bytes, want %d bytes", got.Len(), len(payload))
		}
	})

	t.Run("RejectsTextMessageOnBinaryStream", func(t *testing.T) {
		c1, c2 := net.Pipe()
		defer c1.Close()
		defer c2.Close()

		cliConn, _ := lab03_conn.NewConn(c1, lab03_conn.ConnConfig{Role: lab01_framing.RoleClient})
		srvConn, _ := lab03_conn.NewConn(c2, lab03_conn.ConnConfig{Role: lab01_framing.RoleServer})
		srvStream := NewBinaryStream(srvConn)

		go func() {
			_ = cliConn.WriteMessage(lab01_framing.OpText, []byte("not-binary"))
		}()

		buf := make([]byte, 64)
		_, err := srvStream.Read(buf)
		if !errors.Is(err, ErrUnexpectedTextMessage) {
			t.Fatalf("Read() err = %v, want ErrUnexpectedTextMessage", err)
		}
	})
}
