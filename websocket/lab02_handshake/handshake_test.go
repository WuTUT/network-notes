package lab02_handshake

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"network-labs/websocket/lab01_framing"
)

// ---------- Level 1: RFC 6455 §1.3 官方 Accept Key 向量 ----------

func TestComputeAcceptKey_RFCVector(t *testing.T) {
	// RFC 6455 §1.3 & §4.2.2 官方示例
	const key = "dGhlIHNhbXBsZSBub25jZQ=="
	const want = "s3pPLMBiTxaQ9kYGzzhZRbK+xOo="

	if got := ComputeAcceptKey(key); got != want {
		t.Fatalf("ComputeAcceptKey(%q) = %q, want %q", key, got, want)
	}
}

// ---------- Level 1: Dialer <-> Upgrader 端到端握手 + Lab 1 帧互通 ----------

func TestHandshake_EndToEndWithFramer(t *testing.T) {
	upgrader := &Upgrader{
		Subprotocols: []string{"chat.v1", "echo.v1"},
	}

	serverDone := make(chan error, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		res, err := upgrader.Upgrade(w, r)
		if err != nil {
			serverDone <- err
			return
		}
		defer res.Conn.Close()

		if res.Subprotocol != "echo.v1" {
			serverDone <- fmt.Errorf("server subprotocol = %q, want %q", res.Subprotocol, "echo.v1")
			return
		}

		framer, err := lab01_framing.NewFramer(res.Conn, res.Conn, lab01_framing.Config{Role: lab01_framing.RoleServer})
		if err != nil {
			serverDone <- err
			return
		}
		f, err := framer.ReadFrame()
		if err != nil {
			serverDone <- err
			return
		}
		if err := framer.WriteFrame(lab01_framing.Frame{
			FIN:     true,
			Opcode:  f.Opcode,
			Payload: append([]byte("echo:"), f.Payload...),
		}); err != nil {
			serverDone <- err
			return
		}
		serverDone <- nil
	}))
	defer srv.Close()

	wsURL := "ws" + strings.TrimPrefix(srv.URL, "http") + "/ws"
	dialer := &Dialer{
		Subprotocols:     []string{"json.v2", "echo.v1"},
		HandshakeTimeout: 3 * time.Second,
	}

	res, err := dialer.Dial(context.Background(), wsURL)
	if err != nil {
		t.Fatalf("Dial failed: %v", err)
	}
	defer res.Conn.Close()

	if res.Subprotocol != "echo.v1" {
		t.Fatalf("client subprotocol = %q, want %q", res.Subprotocol, "echo.v1")
	}

	framer, err := lab01_framing.NewFramer(res.Conn, res.Conn, lab01_framing.Config{Role: lab01_framing.RoleClient})
	if err != nil {
		t.Fatalf("NewFramer client: %v", err)
	}
	if err := framer.WriteFrame(lab01_framing.Frame{
		FIN:     true,
		Opcode:  lab01_framing.OpText,
		Payload: []byte("hello-ws"),
	}); err != nil {
		t.Fatalf("WriteFrame: %v", err)
	}

	reply, err := framer.ReadFrame()
	if err != nil {
		t.Fatalf("ReadFrame: %v", err)
	}
	if string(reply.Payload) != "echo:hello-ws" {
		t.Fatalf("reply = %q, want %q", reply.Payload, "echo:hello-ws")
	}

	if err := <-serverDone; err != nil {
		t.Fatalf("server error: %v", err)
	}
}

// ---------- Level 2: 服务端握手合规与 CSWSH Origin 安全校验 ----------

func TestUpgrader_ValidationAndSecurity(t *testing.T) {
	upgrader := &Upgrader{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		res, err := upgrader.Upgrade(w, r)
		if err != nil {
			return
		}
		res.Conn.Close()
	}))
	defer srv.Close()

	addr := strings.TrimPrefix(srv.URL, "http://")

	sendRawHTTP := func(rawReq string) *http.Response {
		t.Helper()
		conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
		if err != nil {
			t.Fatalf("dial raw tcp: %v", err)
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(2 * time.Second))

		if _, err := conn.Write([]byte(rawReq)); err != nil {
			t.Fatalf("write raw req: %v", err)
		}
		resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
		if err != nil {
			t.Fatalf("read response: %v", err)
		}
		return resp
	}

	t.Run("RejectNonGET_405", func(t *testing.T) {
		resp := sendRawHTTP("POST /ws HTTP/1.1\r\nHost: " + addr + "\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n\r\n")
		if resp.StatusCode != http.StatusMethodNotAllowed {
			t.Fatalf("status = %d, want 405", resp.StatusCode)
		}
	})

	t.Run("RejectUnsupportedVersion_426", func(t *testing.T) {
		resp := sendRawHTTP("GET /ws HTTP/1.1\r\nHost: " + addr + "\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Version: 8\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n\r\n")
		if resp.StatusCode != http.StatusUpgradeRequired {
			t.Fatalf("status = %d, want 426", resp.StatusCode)
		}
		if got := resp.Header.Get("Sec-WebSocket-Version"); got != "13" {
			t.Fatalf("Sec-WebSocket-Version header = %q, want 13", got)
		}
	})

	t.Run("RejectBadKeyLength_400", func(t *testing.T) {
		// "c2hvcnQ=" 解码后仅 5 字节（"short"），不满足 RFC 6455 §4.1 强制的 16 字节要求
		resp := sendRawHTTP("GET /ws HTTP/1.1\r\nHost: " + addr + "\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: c2hvcnQ=\r\n\r\n")
		if resp.StatusCode != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", resp.StatusCode)
		}
	})

	t.Run("RejectCrossOrigin_CSWSH_403", func(t *testing.T) {
		resp := sendRawHTTP("GET /ws HTTP/1.1\r\nHost: " + addr + "\r\nOrigin: http://evil.attacker.example\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n\r\n")
		if resp.StatusCode != http.StatusForbidden {
			t.Fatalf("status = %d, want 403", resp.StatusCode)
		}
	})

	t.Run("AcceptFirefoxMultiTokenConnectionHeader_101", func(t *testing.T) {
		resp := sendRawHTTP("GET /ws HTTP/1.1\r\nHost: " + addr + "\r\nOrigin: http://" + addr + "\r\nUpgrade: WebSocket\r\nConnection: keep-alive, Upgrade\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n\r\n")
		if resp.StatusCode != http.StatusSwitchingProtocols {
			t.Fatalf("status = %d, want 101", resp.StatusCode)
		}
		if got := resp.Header.Get("Sec-WebSocket-Accept"); got != "s3pPLMBiTxaQ9kYGzzhZRbK+xOo=" {
			t.Fatalf("Sec-WebSocket-Accept = %q, want RFC vector", got)
		}
	})
}

// ---------- Level 2: 无损 Hijack 验收（抢跑帧不能丢失！） ----------

func TestUpgrader_LosslessHijackWithPipelinedFrame(t *testing.T) {
	gotPayload := make(chan string, 1)
	errCh := make(chan error, 1)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u := &Upgrader{}
		res, err := u.Upgrade(w, r)
		if err != nil {
			errCh <- err
			return
		}
		defer res.Conn.Close()

		framer, err := lab01_framing.NewFramer(res.Conn, res.Conn, lab01_framing.Config{Role: lab01_framing.RoleServer})
		if err != nil {
			errCh <- err
			return
		}
		frame, err := framer.ReadFrame()
		if err != nil {
			errCh <- err
			return
		}
		gotPayload <- string(frame.Payload)
	}))
	defer srv.Close()

	addr := strings.TrimPrefix(srv.URL, "http://")
	conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()

	// 构造 HTTP Upgrade 请求 + 紧跟其后的客户端掩码帧（合并在同一次 Write 中发送，模拟抢跑）
	var pipelined bytes.Buffer
	pipelined.WriteString("GET /ws HTTP/1.1\r\n" +
		"Host: " + addr + "\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Version: 13\r\n" +
		"Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n\r\n")

	cliFramer, _ := lab01_framing.NewFramer(nil, &pipelined, lab01_framing.Config{Role: lab01_framing.RoleClient})
	if err := cliFramer.WriteFrame(lab01_framing.Frame{
		FIN:     true,
		Opcode:  lab01_framing.OpText,
		Payload: []byte("early-bird-frame"),
	}); err != nil {
		t.Fatalf("encode early frame: %v", err)
	}

	if _, err := conn.Write(pipelined.Bytes()); err != nil {
		t.Fatalf("write pipelined bytes: %v", err)
	}

	select {
	case err := <-errCh:
		t.Fatalf("server error: %v", err)
	case msg := <-gotPayload:
		if msg != "early-bird-frame" {
			t.Fatalf("server got %q, want %q (pre-read bufio bytes lost!)", msg, "early-bird-frame")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for server to read pipelined frame (pre-read bytes likely lost)")
	}
}

// ---------- Level 2: 客户端 Dialer 对恶意/异常响应及抢跑帧的校验 ----------

func TestDialer_RejectsInvalidServerResponsesAndPreservesEarlyData(t *testing.T) {
	startFakeServer := func(t *testing.T, handler func(net.Conn)) string {
		t.Helper()
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatalf("listen: %v", err)
		}
		t.Cleanup(func() { ln.Close() })
		go func() {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			defer c.Close()
			handler(c)
		}()
		return "ws://" + ln.Addr().String() + "/ws"
	}

	readClientKey := func(c net.Conn) string {
		br := bufio.NewReader(c)
		req, err := http.ReadRequest(br)
		if err != nil {
			return ""
		}
		return req.Header.Get("Sec-WebSocket-Key")
	}

	t.Run("RejectWrongAcceptKey", func(t *testing.T) {
		url := startFakeServer(t, func(c net.Conn) {
			_ = readClientKey(c)
			_, _ = c.Write([]byte("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: wrong-accept-value==\r\n\r\n"))
		})
		d := &Dialer{HandshakeTimeout: 2 * time.Second}
		if _, err := d.Dial(context.Background(), url); !errors.Is(err, ErrBadHandshake) {
			t.Fatalf("Dial() error = %v, want ErrBadHandshake", err)
		}
	})

	t.Run("RejectUnrequestedSubprotocol", func(t *testing.T) {
		url := startFakeServer(t, func(c net.Conn) {
			key := readClientKey(c)
			accept := ComputeAcceptKey(key)
			_, _ = c.Write([]byte("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " + accept + "\r\nSec-WebSocket-Protocol: evil-proto\r\n\r\n"))
		})
		d := &Dialer{Subprotocols: []string{"chat"}, HandshakeTimeout: 2 * time.Second}
		if _, err := d.Dial(context.Background(), url); !errors.Is(err, ErrSubprotocolMismatch) {
			t.Fatalf("Dial() error = %v, want ErrSubprotocolMismatch", err)
		}
	})

	t.Run("PreserveServerPipelinedFrameAfter101", func(t *testing.T) {
		url := startFakeServer(t, func(c net.Conn) {
			key := readClientKey(c)
			accept := ComputeAcceptKey(key)
			var out bytes.Buffer
			out.WriteString("HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\nConnection: Upgrade\r\nSec-WebSocket-Accept: " + accept + "\r\n\r\n")
			// 服务端在 101 响应头之后同包紧跟一帧服务端欢迎消息
			srvFramer, _ := lab01_framing.NewFramer(nil, &out, lab01_framing.Config{Role: lab01_framing.RoleServer})
			_ = srvFramer.WriteFrame(lab01_framing.Frame{FIN: true, Opcode: lab01_framing.OpText, Payload: []byte("welcome-early")})
			_, _ = c.Write(out.Bytes())
			time.Sleep(200 * time.Millisecond)
		})

		d := &Dialer{HandshakeTimeout: 2 * time.Second}
		res, err := d.Dial(context.Background(), url)
		if err != nil {
			t.Fatalf("Dial failed: %v", err)
		}
		defer res.Conn.Close()

		cliFramer, _ := lab01_framing.NewFramer(res.Conn, res.Conn, lab01_framing.Config{Role: lab01_framing.RoleClient})
		frame, err := cliFramer.ReadFrame()
		if err != nil {
			t.Fatalf("ReadFrame after Dial: %v", err)
		}
		if string(frame.Payload) != "welcome-early" {
			t.Fatalf("got %q, want %q", frame.Payload, "welcome-early")
		}
	})
}
