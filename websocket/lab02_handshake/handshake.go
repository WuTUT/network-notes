package lab02_handshake

import (
	"bufio"
	"context"
	"crypto/rand"
	"crypto/sha1"
	"encoding/base64"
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
	net.Conn
	br *bufio.Reader
}

func (w *wrappedConn) Read(b []byte) (int, error) {
	if w.br.Buffered() > 0 {
		return w.br.Read(b)
	}
	return w.Conn.Read(b)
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
		origin, err := url.Parse(rawOrigin)
		if err != nil {
			return false
		}
		return strings.EqualFold(origin.Host, r.Host)
	}
	if u.CheckOrigin != nil {
		checkFn = u.CheckOrigin
	}
	if !checkFn(r) {
		w.WriteHeader(http.StatusForbidden)
		return nil, ErrForbiddenOrigin
	}

	if !HasHeaderToken(r.Header, "Connection", "Upgrade") || !HasHeaderToken(r.Header, "Upgrade", "websocket") {
		w.WriteHeader(http.StatusBadRequest)
		return nil, ErrBadHandshake
	}

	if r.Header.Get("Sec-WebSocket-Version") != WebSocketVersion {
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

	result := &HandshakeResult{}
	clientProtocols := r.Header.Get("Sec-WebSocket-Protocol")
	if clientProtocols != "" {
	outer:
		for cp := range strings.SplitSeq(clientProtocols, ",") {
			trimmed := strings.TrimSpace(cp)
			for _, sp := range u.Subprotocols {
				if sp == trimmed {
					result.Subprotocol = sp
					break outer
				}
			}
		}
	}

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

	var resp strings.Builder
	resp.WriteString("HTTP/1.1 101 Switching Protocols\r\n")
	resp.WriteString("Upgrade: websocket\r\n")
	resp.WriteString("Connection: Upgrade\r\n")
	resp.WriteString("Sec-WebSocket-Accept: ")
	resp.WriteString(ComputeAcceptKey(wsKey))
	resp.WriteString("\r\n")
	if result.Subprotocol != "" {
		resp.WriteString("Sec-WebSocket-Protocol: ")
		resp.WriteString(result.Subprotocol)
		resp.WriteString("\r\n")
	}
	resp.WriteString("\r\n")

	if _, err := rw.WriteString(resp.String()); err != nil {
		_ = conn.Close()
		return nil, err
	}
	if err := rw.Flush(); err != nil {
		_ = conn.Close()
		return nil, err
	}

	result.Conn = &wrappedConn{Conn: conn, br: rw.Reader}
	return result, nil
}

// Dial 向目标 ws:// URL 发起 HTTP/1.1 Upgrade 握手并严格校验服务端 101 响应。
func (d *Dialer) Dial(ctx context.Context, rawURL string) (*HandshakeResult, error) {
	u, err := url.Parse(rawURL)
	if err != nil || (u.Scheme != "ws" && u.Scheme != "wss") || u.Host == "" {
		return nil, ErrBadHandshake
	}

	host := u.Host
	if u.Port() == "" {
		if u.Scheme == "wss" {
			host = net.JoinHostPort(u.Hostname(), "443")
		} else {
			host = net.JoinHostPort(u.Hostname(), "80")
		}
	}

	dialer := &net.Dialer{Timeout: d.HandshakeTimeout}
	conn, err := dialer.DialContext(ctx, "tcp", host)
	if err != nil {
		return nil, err
	}

	succeeded := false
	defer func() {
		if !succeeded {
			_ = conn.Close()
		}
	}()

	if d.HandshakeTimeout > 0 {
		_ = conn.SetDeadline(time.Now().Add(d.HandshakeTimeout))
	}

	reqURL := *u
	if reqURL.Scheme == "wss" {
		reqURL.Scheme = "https"
	} else {
		reqURL.Scheme = "http"
	}
	if reqURL.Path == "" {
		reqURL.Path = "/"
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, reqURL.String(), nil)
	if err != nil {
		return nil, ErrBadHandshake
	}
	for k, vals := range d.Header {
		for _, v := range vals {
			req.Header.Add(k, v)
		}
	}

	nonce := [16]byte{}
	nonceSource := d.KeySource
	if nonceSource == nil {
		nonceSource = rand.Reader
	}
	if _, err := io.ReadFull(nonceSource, nonce[:]); err != nil {
		return nil, err
	}
	encodedKey := base64.StdEncoding.EncodeToString(nonce[:])

	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Sec-WebSocket-Key", encodedKey)
	req.Header.Set("Sec-WebSocket-Version", WebSocketVersion)
	if len(d.Subprotocols) > 0 {
		req.Header.Set("Sec-WebSocket-Protocol", strings.Join(d.Subprotocols, ", "))
	}

	if err := req.Write(conn); err != nil {
		return nil, ErrBadHandshake
	}

	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, req)
	if err != nil {
		return nil, ErrBadHandshake
	}
	if resp.StatusCode != http.StatusSwitchingProtocols {
		return nil, ErrBadHandshake
	}
	if !HasHeaderToken(resp.Header, "Upgrade", "websocket") || !HasHeaderToken(resp.Header, "Connection", "Upgrade") {
		return nil, ErrBadHandshake
	}
	if ComputeAcceptKey(encodedKey) != resp.Header.Get("Sec-WebSocket-Accept") {
		return nil, ErrBadHandshake
	}

	result := &HandshakeResult{}
	srvProto := strings.TrimSpace(resp.Header.Get("Sec-WebSocket-Protocol"))
	if srvProto != "" {
		matched := false
		for _, cp := range d.Subprotocols {
			if cp == srvProto {
				result.Subprotocol = cp
				matched = true
				break
			}
		}
		if !matched {
			return nil, ErrSubprotocolMismatch
		}
	}

	if d.HandshakeTimeout > 0 {
		_ = conn.SetDeadline(time.Time{})
	}
	succeeded = true
	result.Conn = &wrappedConn{Conn: conn, br: br}
	return result, nil
}
