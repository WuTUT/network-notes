package lab02_handshake

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ComputeAcceptKey 按 RFC 6455 §4.2.2 计算 Sec-WebSocket-Accept 响应值。
func ComputeAcceptKey(challengeKey string) string {
	h := sha1.New()
	h.Write([]byte(challengeKey))
	h.Write([]byte(MagicGUID))
	return base64.StdEncoding.EncodeToString(h.Sum(nil))
}

type wrappedConn struct {
	conn net.Conn
	br   *bufio.Reader
}

func (w *wrappedConn) Read(b []byte) (n int, err error) {
	if w.br.Buffered() > 0 {
		return w.br.Read(b)
	}
	return w.conn.Read(b)
}

func (w *wrappedConn) Write(b []byte) (n int, err error) {
	return w.conn.Write(b)
}

func (w *wrappedConn) Close() error {
	return w.conn.Close()
}

func (w *wrappedConn) LocalAddr() net.Addr {
	return w.conn.LocalAddr()
}

func (w *wrappedConn) RemoteAddr() net.Addr {
	return w.conn.RemoteAddr()
}

func (w *wrappedConn) SetDeadline(t time.Time) error {
	return w.conn.SetDeadline(t)
}

func (w *wrappedConn) SetReadDeadline(t time.Time) error {
	return w.conn.SetReadDeadline(t)
}

func (w *wrappedConn) SetWriteDeadline(t time.Time) error {
	return w.conn.SetWriteDeadline(t)
}

// Upgrade 校验 HTTP/1.1 Upgrade 请求，执行安全检查与子协议协商，
// 接管底层 TCP 连接并返回包含预读缓冲的无损连接。
func (u *Upgrader) Upgrade(w http.ResponseWriter, r *http.Request) (*HandshakeResult, error) {

	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return nil, ErrBadHandshake
	}
	if !r.ProtoAtLeast(1, 1) {
		w.WriteHeader(http.StatusBadRequest)
		return nil, ErrBadHandshake
	}

	checkFn := func(r *http.Request) bool {
		rawOrigin := r.Header.Get("Origin")
		if rawOrigin == "" {
			return true
		}
		origin, _ := url.Parse(rawOrigin)
		if !strings.EqualFold(origin.Host, r.Host) {
			return false
		}
		return true
	}

	if u.CheckOrigin != nil {
		checkFn = u.CheckOrigin
	}
	if !checkFn(r) {
		w.WriteHeader(http.StatusForbidden)
		return nil, ErrForbiddenOrigin
	}

	if !HasHeaderToken(r.Header, "Connection", "Upgrade") || !HasHeaderToken(r.Header, "Upgrade", "websocket") {
		return nil, ErrBadHandshake
	}

	if r.Header.Get("Sec-WebSocket-Version") != "13" {
		w.Header().Set("Sec-WebSocket-Version", WebSocketVersion)
		w.WriteHeader(http.StatusUpgradeRequired)
		return nil, ErrUnsupportedVersion
	}

	wsKey := r.Header.Get("Sec-WebSocket-Key")
	decodeWsKey, err := base64.StdEncoding.DecodeString(wsKey)
	if err != nil || len(decodeWsKey) != 16 {
		w.WriteHeader(http.StatusBadRequest)
		return nil, ErrBadHandshake
	}
	w.Header().Set("Sec-WebSocket-Accept", ComputeAcceptKey(string(wsKey)))

	result := &HandshakeResult{}
	clientProtocols := r.Header.Get("Sec-WebSocket-Protocol")

	if clientProtocols != "" {
	outer:
		for cp := range strings.SplitSeq(clientProtocols, ",") {
			trimed := strings.TrimSpace(cp)
			for _, sp := range u.Subprotocols {
				if sp == trimed {
					w.Header().Set("Sec-WebSocket-Protocol", sp)
					result.Subprotocol = sp
					break outer
				}
			}
		}
	}

	w.Header().Set("Upgrade", "websocket")
	w.Header().Set("Connection", "Upgrade")
	w.Header().Set("Sec-WebSocket-Version", WebSocketVersion)

	w.WriteHeader(http.StatusSwitchingProtocols)
	hij, ok := w.(http.Hijacker)
	if !ok {
		w.WriteHeader(http.StatusInternalServerError)
		return nil, ErrHijackNotSupported
	}
	conn, rw, err := hij.Hijack()
	if err != nil {
		w.WriteHeader(http.StatusInternalServerError)
		return nil, ErrHijackNotSupported
	}

	rw.Flush()
	result.Conn = &wrappedConn{conn, rw.Reader}
	return result, nil
}

// Dial 向目标 ws:// URL 发起 HTTP/1.1 Upgrade 握手并严格校验服务端 101 响应。
func (d *Dialer) Dial(ctx context.Context, rawURL string) (*HandshakeResult, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, ErrBadHandshake
	}
	if u.Scheme != "ws" && u.Scheme != "wss" {
		return nil, ErrBadHandshake
	}

	dialer := &net.Dialer{Timeout: d.HandshakeTimeout}
	conn, err := dialer.DialContext(ctx, "tcp", u.Host)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, err
	}

	nonce := [16]byte{}
	nonceSource := d.KeySource
	if nonceSource == nil {
		nonceSource = rand.Reader
	}
	_, err = nonceSource.Read(nonce[:])
	if err != nil {
		return nil, err
	}
	encodeOnce := base64.StdEncoding.EncodeToString(nonce[:])

	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Sec-WebSocket-Key", encodeOnce)
	req.Header.Set("Sec-WebSocket-Version", WebSocketVersion)
	req.Header.Set("Sec-WebSocket-Protocol", strings.Join(d.Subprotocols, ","))

	err = req.Write(conn)
	if err != nil {
		return nil, ErrBadHandshake
	}
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, req)
	if resp.StatusCode != http.StatusSwitchingProtocols {
		body, _ := io.ReadAll(resp.Body)
		fmt.Printf("详细原因: %s\n", body)
		return nil, ErrBadHandshake
	}

	if ComputeAcceptKey(encodeOnce) != resp.Header.Get("Sec-WebSocket-Accept") {
		return nil, ErrBadHandshake
	}

	result := &HandshakeResult{}

	if len(d.Subprotocols) != 0 {
		match_proto := false
		srv_protol := strings.TrimSpace(resp.Header.Get("Sec-WebSocket-Protocol"))
		for _, cl_proto := range d.Subprotocols {
			if cl_proto == srv_protol {
				result.Subprotocol = cl_proto
				match_proto = true
				break
			}
		}
		if !match_proto {
			return nil, ErrSubprotocolMismatch
		}
	}

	result.Conn = &wrappedConn{conn, br}
	return result, nil
}
