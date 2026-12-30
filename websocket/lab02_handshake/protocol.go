package lab02_handshake

import (
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
)

const (
	// MagicGUID 是 RFC 6455 §1.3 定义的全局唯一常量字符串，用于计算 Sec-WebSocket-Accept。
	MagicGUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

	// WebSocketVersion 是 RFC 6455 规定的唯一标准协议版本号。
	WebSocketVersion = "13"
)

// HandshakeResult 封装握手成功后移交给帧层（Lab 1）或会话层（Lab 3）的结果。
type HandshakeResult struct {
	// Conn 是已完成协议切换且保留了所有 HTTP 预读字节的无损底层连接。
	Conn net.Conn

	// Subprotocol 是双方协商选中的子协议名称；若未协商或无交集则为空字符串。
	Subprotocol string
}

// Upgrader 配置服务端 HTTP/1.1 Upgrade 握手策略。
type Upgrader struct {
	// CheckOrigin 用于防御跨站 WebSocket 劫持（CSWSH）。
	// 若为 nil，采用默认同源校验：无 Origin 请求头（如非浏览器 CLI 客户端）直接放行；
	// 存在 Origin 头时，要求解析出的 Origin Host 与 r.Host 大小写不敏感一致。
	CheckOrigin func(r *http.Request) bool

	// Subprotocols 列出服务端支持的子协议列表。
	// 若客户端在 Sec-WebSocket-Protocol 中提供了多个候选，服务端最多选择其中一个返回。
	Subprotocols []string
}

// Dialer 配置客户端发起 WebSocket 握手的参数。
type Dialer struct {
	// Subprotocols 是客户端希望协商的候选子协议列表。
	Subprotocols []string

	// Header 允许调用方附加额外 HTTP 请求头（如 Origin、Authorization、Cookie）。
	Header http.Header

	// KeySource 提供生成 Sec-WebSocket-Key 所需的 16 字节随机数据。
	// 若为 nil，默认使用 crypto/rand.Reader；测试中可注入确定性读取器。
	KeySource io.Reader

	// HandshakeTimeout 限制单次 TCP 建连与 HTTP Upgrade 握手的总时长（<= 0 表示不额外附加超时）。
	HandshakeTimeout time.Duration
}

// 哨兵错误集合：定义握手阶段各类协议违规与安全拒绝语义。
var (
	ErrNotImplemented      = errors.New("lab02_handshake: not implemented")
	ErrBadHandshake        = errors.New("lab02_handshake: bad websocket handshake")
	ErrForbiddenOrigin     = errors.New("lab02_handshake: origin not allowed")
	ErrUnsupportedVersion  = errors.New("lab02_handshake: unsupported websocket version")
	ErrHijackNotSupported  = errors.New("lab02_handshake: response writer does not support hijack")
	ErrSubprotocolMismatch = errors.New("lab02_handshake: server selected unrequested subprotocol")
)

// HasHeaderToken 是一个参考辅助函数：按 RFC 7230 规则检查 HTTP 头的逗号分隔 token 列表中
// 是否包含目标 token（大小写不敏感，自动去除首尾空白）。
// 例如：Connection 头可能是 "keep-alive, Upgrade" 或分多行发送，直接做字符串相等判断会出错。
func HasHeaderToken(h http.Header, key, token string) bool {
	for _, v := range h.Values(key) {
		for _, part := range strings.Split(v, ",") {
			if strings.EqualFold(strings.TrimSpace(part), token) {
				return true
			}
		}
	}
	return false
}
