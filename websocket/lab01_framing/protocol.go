package lab01_framing

import (
	"errors"
	"fmt"
	"io"
)

// Opcode 表示 RFC 6455 §5.2 中 4-bit 帧操作码。
type Opcode uint8

const (
	// 数据帧操作码（Data Frames，最高位为 0）
	OpContinuation Opcode = 0x0 // 分片消息的后续帧
	OpText         Opcode = 0x1 // UTF-8 文本帧
	OpBinary       Opcode = 0x2 // 原始二进制帧

	// 控制帧操作码（Control Frames，最高位为 1，即 0x8 ~ 0xF）
	OpClose Opcode = 0x8 // 连接关闭帧
	OpPing  Opcode = 0x9 // 心跳探测帧
	OpPong  Opcode = 0xA // 心跳响应帧
)

// IsControl 判断该操作码是否为控制帧（RFC 6455 §5.5：最高位为 1 的所有操作码 0x8~0xF 均属于控制帧）。
func (op Opcode) IsControl() bool {
	return op&0x08 != 0
}

// IsData 判断该操作码是否为 RFC 6455 定义的已知数据帧类型。
func (op Opcode) IsData() bool {
	return op == OpContinuation || op == OpText || op == OpBinary
}

// IsKnown 判断该操作码是否为 RFC 6455 基础规范定义的 6 种合法操作码之一。
// 未定义的保留操作码（0x3~0x7、0xB~0xF）在未协商扩展时必须视为协议错误。
func (op Opcode) IsKnown() bool {
	switch op {
	case OpContinuation, OpText, OpBinary, OpClose, OpPing, OpPong:
		return true
	default:
		return false
	}
}

// String 返回便于日志与调试阅读的操作码名称。
func (op Opcode) String() string {
	switch op {
	case OpContinuation:
		return "Continuation(0x0)"
	case OpText:
		return "Text(0x1)"
	case OpBinary:
		return "Binary(0x2)"
	case OpClose:
		return "Close(0x8)"
	case OpPing:
		return "Ping(0x9)"
	case OpPong:
		return "Pong(0xA)"
	default:
		return fmt.Sprintf("Unknown(0x%X)", uint8(op))
	}
}

// Role 表示当前 Framer 在 WebSocket 连接中的角色。
// RFC 6455 §5.1 对客户端和服务端施加了非对称的掩码规则。
type Role uint8

const (
	RoleClient Role = iota + 1 // 客户端：发送必须掩码，接收必须无掩码
	RoleServer                 // 服务端：发送必须无掩码，接收必须有掩码
)

const (
	// MaxControlPayload 是 RFC 6455 §5.5 规定的控制帧最大载荷字节数。
	MaxControlPayload = 125

	// DefaultMaxPayloadSize 是未显式指定 MaxPayloadSize 时的默认单帧上限（1 MiB）。
	DefaultMaxPayloadSize int64 = 1 << 20
)

// Frame 表示解码后（或待编码）的单个 WebSocket 逻辑帧。
// 注意：MASK 标志位与 Masking-Key 属于线格式传输细节，由 Framer 依据 Role 自动处理，
// 刻意不暴露在 Frame 结构体中，以防止调用方忘记掩码或复用固定密钥。
type Frame struct {
	FIN     bool
	RSV1    bool
	RSV2    bool
	RSV3    bool
	Opcode  Opcode
	Payload []byte
}

// Config 配置 Framer 的角色、防御上限与掩码随机源。
type Config struct {
	// Role 指定当前端点身份（必须为 RoleClient 或 RoleServer）。
	Role Role

	// MaxPayloadSize 限制单帧允许读取的最大载荷字节数，防止恶意超大长度触发 OOM。
	// 若 <= 0，使用 DefaultMaxPayloadSize。
	MaxPayloadSize int64

	// MaskSource 提供客户端发送帧时所需的 4 字节随机掩码密钥。
	// 若为 nil，默认使用 crypto/rand.Reader；测试中可注入确定性读取器以验证精确线格式。
	MaskSource io.Reader
}

// 哨兵错误集合：定义帧层所有可观测的协议违规与防御触发语义。
var (
	ErrNotImplemented         = errors.New("lab01_framing: not implemented")
	ErrInvalidRole            = errors.New("lab01_framing: invalid role")
	ErrReservedBits           = errors.New("lab01_framing: non-zero reserved bits without extension")
	ErrUnknownOpcode          = errors.New("lab01_framing: unknown or reserved opcode")
	ErrFragmentedControl      = errors.New("lab01_framing: control frame must not be fragmented")
	ErrControlPayloadTooLarge = errors.New("lab01_framing: control frame payload exceeds 125 bytes")
	ErrMaskViolation          = errors.New("lab01_framing: masking rule violated for peer role")
	ErrInvalidPayloadLen      = errors.New("lab01_framing: invalid or non-minimal payload length encoding")
	ErrFrameTooLarge          = errors.New("lab01_framing: frame payload exceeds configured limit")
)

// HeaderSize 是一个参考辅助函数：根据载荷长度与是否启用掩码，计算 RFC 6455 §5.2 最小帧头字节数。
// 返回值范围为 2 ~ 14 字节。
func HeaderSize(payloadLen int, masked bool) int {
	size := 2
	switch {
	case payloadLen <= 125:
		// 7-bit 基础长度直接嵌入第 2 字节
	case payloadLen <= 65535:
		size += 2 // 16-bit 扩展长度
	default:
		size += 8 // 64-bit 扩展长度
	}
	if masked {
		size += 4 // 4-byte Masking-Key
	}
	return size
}
