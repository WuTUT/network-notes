package lab03_conn

import (
	"bytes"
	"encoding/binary"
	"errors"
	"net"
	"testing"
	"time"

	"network-labs/websocket/lab01_framing"
)

func newPipePair(t *testing.T, cliCfg, srvCfg ConnConfig) (*Conn, *Conn) {
	t.Helper()
	c1, c2 := net.Pipe()
	t.Cleanup(func() {
		_ = c1.Close()
		_ = c2.Close()
	})
	cliCfg.Role = lab01_framing.RoleClient
	srvCfg.Role = lab01_framing.RoleServer
	cli, err := NewConn(c1, cliCfg)
	if err != nil {
		t.Fatalf("NewConn client: %v", err)
	}
	srv, err := NewConn(c2, srvCfg)
	if err != nil {
		t.Fatalf("NewConn server: %v", err)
	}
	return cli, srv
}

// ---------- Level 1: 基本文本/二进制收发与 WriteFragmented ----------

func TestConn_BasicAndFragmentedRoundTrip(t *testing.T) {
	cli, srv := newPipePair(t, ConnConfig{}, ConnConfig{})

	go func() {
		_ = cli.WriteMessage(lab01_framing.OpText, []byte("hello websocket"))
		_ = cli.WriteMessage(lab01_framing.OpBinary, []byte{0xff, 0x00, 0xfe, 0x80})
		_ = cli.WriteFragmented(lab01_framing.OpText, bytes.Repeat([]byte("你好世界"), 20), 17)
	}()

	op, data, err := srv.ReadMessage()
	if err != nil || op != lab01_framing.OpText || string(data) != "hello websocket" {
		t.Fatalf("msg1 = (%v, %q, %v)", op, data, err)
	}

	op, data, err = srv.ReadMessage()
	if err != nil || op != lab01_framing.OpBinary || !bytes.Equal(data, []byte{0xff, 0x00, 0xfe, 0x80}) {
		t.Fatalf("msg2 = (%v, %x, %v)", op, data, err)
	}

	op, data, err = srv.ReadMessage()
	want := bytes.Repeat([]byte("你好世界"), 20)
	if err != nil || op != lab01_framing.OpText || !bytes.Equal(data, want) {
		t.Fatalf("msg3 fragmented mismatch: op=%v len=%d err=%v", op, len(data), err)
	}
}

// ---------- Level 2: Autobahn 5.x 分片跨多字节 UTF-8 + 中途 Ping 控制帧插队 ----------

func TestConn_FragmentedUTF8WithInterleavedPing(t *testing.T) {
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()

	srv, err := NewConn(c2, ConnConfig{Role: lab01_framing.RoleServer})
	if err != nil {
		t.Fatalf("NewConn server: %v", err)
	}

	// 客户端侧直接使用底层 Framer 手工构造跨分片 UTF-8 + 插队 Ping 的精确帧序列
	cliFramer, err := lab01_framing.NewFramer(c1, c1, lab01_framing.Config{Role: lab01_framing.RoleClient})
	if err != nil {
		t.Fatalf("NewFramer: %v", err)
	}

	// "世" = E4 B8 96, "界" = E7 95 8C -> 故意把 "世" 拆进 3 个分片并在中途插队 Ping！
	pongGot := make(chan []byte, 1)
	go func() {
		_ = cliFramer.WriteFrame(lab01_framing.Frame{FIN: false, Opcode: lab01_framing.OpText, Payload: []byte{0xE4}})
		_ = cliFramer.WriteFrame(lab01_framing.Frame{FIN: true, Opcode: lab01_framing.OpPing, Payload: []byte("mid-ping")})
		// 立即读取服务端回发的 Pong
		f, err := cliFramer.ReadFrame()
		if err == nil && f.Opcode == lab01_framing.OpPong {
			pongGot <- f.Payload
		}
		_ = cliFramer.WriteFrame(lab01_framing.Frame{FIN: false, Opcode: lab01_framing.OpContinuation, Payload: []byte{0xB8}})
		_ = cliFramer.WriteFrame(lab01_framing.Frame{FIN: true, Opcode: lab01_framing.OpContinuation, Payload: []byte{0x96, 0xE7, 0x95, 0x8C}})
	}()

	op, msg, err := srv.ReadMessage()
	if err != nil {
		t.Fatalf("ReadMessage: %v", err)
	}
	if op != lab01_framing.OpText || string(msg) != "世界" {
		t.Fatalf("got (%v, %q), want (Text, %q)", op, msg, "世界")
	}

	select {
	case p := <-pongGot:
		if string(p) != "mid-ping" {
			t.Fatalf("pong payload = %q, want %q", p, "mid-ping")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("did not receive Pong for interleaved Ping")
	}
}

// ---------- Level 2: Autobahn 5.x/6.x/10.4 协议违规（非法分片、非法 UTF-8、超大消息） ----------

func TestConn_ProtocolViolationsSendProperCloseCode(t *testing.T) {
	tests := []struct {
		name          string
		readLimit     int64
		sendFrames    []lab01_framing.Frame
		wantErr       error
		wantCloseCode CloseCode
	}{
		{
			name: "Autobahn_5.9_UnexpectedContinuationWithoutStart",
			sendFrames: []lab01_framing.Frame{
				{FIN: true, Opcode: lab01_framing.OpContinuation, Payload: []byte("orphan")},
			},
			wantErr:       ErrProtocol,
			wantCloseCode: CloseProtocolError,
		},
		{
			name: "Autobahn_5.10_NewDataFrameBeforeFragmentFinished",
			sendFrames: []lab01_framing.Frame{
				{FIN: false, Opcode: lab01_framing.OpText, Payload: []byte("part1")},
				{FIN: true, Opcode: lab01_framing.OpText, Payload: []byte("illegal-new-start")},
			},
			wantErr:       ErrProtocol,
			wantCloseCode: CloseProtocolError,
		},
		{
			name: "Autobahn_6.4_InvalidUTF8InTextMessage",
			sendFrames: []lab01_framing.Frame{
				{FIN: true, Opcode: lab01_framing.OpText, Payload: []byte{0xC0, 0xAF, 0xFF}},
			},
			wantErr:       ErrInvalidUTF8,
			wantCloseCode: CloseInvalidPayload,
		},
		{
			name:      "DoS_FragmentedMessageExceedsReadLimit",
			readLimit: 64,
			sendFrames: []lab01_framing.Frame{
				{FIN: false, Opcode: lab01_framing.OpBinary, Payload: make([]byte, 40)},
				{FIN: true, Opcode: lab01_framing.OpContinuation, Payload: make([]byte, 40)},
			},
			wantErr:       ErrMessageTooBig,
			wantCloseCode: CloseMessageTooBig,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			c1, c2 := net.Pipe()
			defer c1.Close()
			defer c2.Close()

			srv, err := NewConn(c2, ConnConfig{
				Role:      lab01_framing.RoleServer,
				ReadLimit: tc.readLimit,
			})
			if err != nil {
				t.Fatalf("NewConn: %v", err)
			}

			cliFramer, _ := lab01_framing.NewFramer(c1, c1, lab01_framing.Config{Role: lab01_framing.RoleClient})
			closeFrameCh := make(chan lab01_framing.Frame, 1)

			go func() {
				for _, fr := range tc.sendFrames {
					if err := cliFramer.WriteFrame(fr); err != nil {
						return
					}
				}
				f, err := cliFramer.ReadFrame()
				if err == nil {
					closeFrameCh <- f
				}
			}()

			_, _, err = srv.ReadMessage()
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("ReadMessage() error = %v, want %v", err, tc.wantErr)
			}

			select {
			case cf := <-closeFrameCh:
				if cf.Opcode != lab01_framing.OpClose || len(cf.Payload) < 2 {
					t.Fatalf("peer got frame %+v, want Close frame with code %d", cf, tc.wantCloseCode)
				}
				gotCode := CloseCode(binary.BigEndian.Uint16(cf.Payload[:2]))
				if gotCode != tc.wantCloseCode {
					t.Fatalf("sent Close code = %d, want %d", gotCode, tc.wantCloseCode)
				}
			case <-time.After(2 * time.Second):
				t.Fatalf("expected server to send Close(%d) before failing", tc.wantCloseCode)
			}
		})
	}
}

// ---------- Level 2: Autobahn 7.x 优雅关闭握手 FSM 与非法 Close 帧校验 ----------

func TestConn_CloseHandshakeAndInvalidCloseFrames(t *testing.T) {
	t.Run("GracefulCloseEchoAndIdempotency", func(t *testing.T) {
		cli, srv := newPipePair(t, ConnConfig{}, ConnConfig{})

		done := make(chan error, 1)
		go func() {
			_, _, err := srv.ReadMessage()
			done <- err
		}()

		if err := cli.Close(CloseNormalClosure, "bye-now"); err != nil {
			t.Fatalf("cli.Close: %v", err)
		}
		// 幂等关闭：二次调用不应 panic 或失败
		_ = cli.Close(CloseNormalClosure, "bye-again")

		// 关闭后禁止再发业务消息
		if err := cli.WriteMessage(lab01_framing.OpText, []byte("too-late")); !errors.Is(err, ErrConnClosed) {
			t.Fatalf("WriteMessage after Close = %v, want ErrConnClosed", err)
		}

		err := <-done
		var ce *CloseError
		if !errors.As(err, &ce) {
			t.Fatalf("server ReadMessage err = %v, want *CloseError", err)
		}
		if ce.Code != CloseNormalClosure || ce.Reason != "bye-now" {
			t.Fatalf("CloseError = %+v, want {1000, bye-now}", ce)
		}
	})

	badClosePayloads := []struct {
		name          string
		payload       []byte
		wantErr       error
		wantCloseCode CloseCode
	}{
		{"Autobahn_7.3.2_OneByteClosePayload", []byte{0x03}, ErrProtocol, CloseProtocolError},
		{"Autobahn_7.9.1_ForbiddenCode1005OnWire", FormatClosePayload(CloseNoStatusReceived, ""), ErrProtocol, CloseProtocolError},
		{"Autobahn_7.9.2_ForbiddenCode1006OnWire", FormatClosePayload(CloseAbnormalClosure, ""), ErrProtocol, CloseProtocolError},
		{"Autobahn_7.9.3_ForbiddenCode1015OnWire", FormatClosePayload(CloseTLSHandshake, ""), ErrProtocol, CloseProtocolError},
		{"Autobahn_7.9.4_Code999OutOfRange", FormatClosePayload(999, ""), ErrProtocol, CloseProtocolError},
		{"Autobahn_7.5.1_InvalidUTF8CloseReason", append([]byte{0x03, 0xe8}, 0xff, 0xfe), ErrInvalidUTF8, CloseInvalidPayload},
	}

	for _, tc := range badClosePayloads {
		t.Run(tc.name, func(t *testing.T) {
			c1, c2 := net.Pipe()
			defer c1.Close()
			defer c2.Close()

			srv, _ := NewConn(c2, ConnConfig{Role: lab01_framing.RoleServer})
			cliFramer, _ := lab01_framing.NewFramer(c1, c1, lab01_framing.Config{Role: lab01_framing.RoleClient})

			replyCh := make(chan lab01_framing.Frame, 1)
			go func() {
				_ = cliFramer.WriteFrame(lab01_framing.Frame{FIN: true, Opcode: lab01_framing.OpClose, Payload: tc.payload})
				if f, err := cliFramer.ReadFrame(); err == nil {
					replyCh <- f
				}
			}()

			_, _, err := srv.ReadMessage()
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("ReadMessage err = %v, want %v", err, tc.wantErr)
			}

			select {
			case f := <-replyCh:
				if f.Opcode != lab01_framing.OpClose || len(f.Payload) < 2 {
					t.Fatalf("expected Close reply, got %+v", f)
				}
				if got := CloseCode(binary.BigEndian.Uint16(f.Payload[:2])); got != tc.wantCloseCode {
					t.Fatalf("reply Close code = %d, want %d", got, tc.wantCloseCode)
				}
			case <-time.After(2 * time.Second):
				t.Fatalf("timed out waiting for Close(%d)", tc.wantCloseCode)
			}
		})
	}
}

// ---------- Level 1: Pong 回调验证 ----------

func TestConn_PingPongHandler(t *testing.T) {
	cli, srv := newPipePair(t, ConnConfig{}, ConnConfig{})
	pongCh := make(chan string, 1)
	cli.SetPongHandler(func(payload []byte) {
		pongCh <- string(payload)
	})

	// 服务端需要调用 ReadMessage 驱动读循环来接收并自动回复 Ping
	go func() {
		_, _, _ = srv.ReadMessage()
	}()
	go func() {
		_, _, _ = cli.ReadMessage()
	}()

	if err := cli.Ping([]byte("hb-42")); err != nil {
		t.Fatalf("Ping: %v", err)
	}

	select {
	case got := <-pongCh:
		if got != "hb-42" {
			t.Fatalf("Pong payload = %q, want %q", got, "hb-42")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for Pong callback")
	}
}
