package lab03_conn

import (
	"encoding/binary"
	"errors"
	"fmt"

	"network-labs/websocket/lab01_framing"
)

// CloseCode 表示 RFC 6455 §7.4 定义的 16-bit 关闭状态码。
type CloseCode uint16

const (
	CloseNormalClosure      CloseCode = 1000 // 正常关闭
	CloseGoingAway          CloseCode = 1001 // 端点离开（如页面关闭或服务端重启）
	CloseProtocolError      CloseCode = 1002 // 协议违规（如非法分片、非法 Close 码）
	CloseUnsupportedData    CloseCode = 1003 // 无法处理的数据类型
	CloseNoStatusReceived   CloseCode = 1005 // [仅本地使用，严禁在线上传输] 对端发来空载荷 Close 帧
	CloseAbnormalClosure    CloseCode = 1006 // [仅本地使用，严禁在线上传输] 未收到 Close 帧即异常断链
	CloseInvalidPayload     CloseCode = 1007 // 载荷数据格式非法（如文本帧或 Close 原因含非法 UTF-8）
	ClosePolicyViolation    CloseCode = 1008 // 违反业务策略
	CloseMessageTooBig      CloseCode = 1009 // 消息总大小超过接收方上限
	CloseMandatoryExtension CloseCode = 1010 // 客户端期望的必选扩展未被服务端协商
	CloseInternalServerErr  CloseCode = 1011 // 服务端内部意外错误
	CloseTLSHandshake       CloseCode = 1015 // [仅本地使用，严禁在线上传输] TLS 握手失败
)

// CloseError 表示从对端收到的规范关闭信号（ReadMessage 遇到对端 Close 帧时返回此错误类型）。
type CloseError struct {
	Code   CloseCode
	Reason string
}

func (e *CloseError) Error() string {
	if e.Reason == "" {
		return fmt.Sprintf("websocket close %d", e.Code)
	}
	return fmt.Sprintf("websocket close %d: %s", e.Code, e.Reason)
}

// ConnConfig 配置 WebSocket 会话引擎的角色、安全上限与控制帧回调。
type ConnConfig struct {
	// Role 决定底层 Framer 的掩码方向（RoleClient 或 RoleServer）。
	Role lab01_framing.Role

	// ReadLimit 限制单条完整重组消息的最大字节数（防分片 OOM 攻击）。
	// 若 <= 0，默认 1 MiB。
	ReadLimit int64

	// MaxFrameSize 限制单个帧的最大载荷（<= 0 时沿用 ReadLimit 或默认 1 MiB）。
	MaxFrameSize int64

	// OnPing 可选回调：收到对端 Ping 时调用。若为 nil，Conn 自动回发携带相同载荷的 Pong 帧。
	OnPing func(payload []byte) error

	// OnPong 可选回调：收到对端 Pong 时调用（Lab 4 心跳保活用此重置读超时）。
	OnPong func(payload []byte)
}

const DefaultReadLimit int64 = 1 << 20

// 哨兵错误集合：定义会话层可观测的协议与状态错误。
var (
	ErrNotImplemented     = errors.New("lab03_conn: not implemented")
	ErrProtocol           = errors.New("lab03_conn: protocol error")
	ErrInvalidUTF8        = errors.New("lab03_conn: invalid utf-8 payload")
	ErrMessageTooBig      = errors.New("lab03_conn: message exceeds read limit")
	ErrConnClosed         = errors.New("lab03_conn: connection closed")
	ErrInvalidMessageType = errors.New("lab03_conn: message opcode must be text or binary")
)

// IsValidWireCloseCode 是一个参考辅助函数：按 RFC 6455 §7.4.1 & §7.4.2 判定状态码
// 是否允许出现在网络传输的 Close 帧载荷中。
// 特别注意：1004、1005、1006、1015 虽有语义定义，但 RFC 严禁将其写入网线上的 Close 帧！
func IsValidWireCloseCode(code CloseCode) bool {
	switch {
	case code >= 1000 && code <= 1003:
		return true
	case code >= 1007 && code <= 1011:
		return true
	case code >= 3000 && code <= 4999:
		return true
	default:
		return false
	}
}

// FormatClosePayload 是一个参考辅助函数：将状态码与可选 UTF-8 原因编码为 RFC 6455 §5.5.1 Close 帧载荷。
// 若总长度超过 125 字节，会按安全边界截断原因字符串以避免构造非法控制帧。
func FormatClosePayload(code CloseCode, reason string) []byte {
	maxReason := lab01_framing.MaxControlPayload - 2
	if len(reason) > maxReason {
		reason = reason[:maxReason]
	}
	buf := make([]byte, 2+len(reason))
	binary.BigEndian.PutUint16(buf[:2], uint16(code))
	copy(buf[2:], reason)
	return buf
}
