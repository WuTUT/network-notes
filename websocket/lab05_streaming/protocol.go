package lab05_streaming

import (
	"errors"

	"network-labs/websocket/lab01_framing"
)

const (
	// DefaultWriteBufSize 是 NextWriter 未指定缓冲大小时的默认分片阈值（4 KiB）。
	DefaultWriteBufSize = 4096

	// DefaultReadLimit 是单条消息允许读取的最大总字节数（1 MiB）。
	DefaultReadLimit int64 = 1 << 20

	// UTF8Accept 与 UTF8Reject 是 Bjoern Hoehrmann UTF-8 DFA 的接受态与拒绝态常量。
	UTF8Accept uint8 = 0
	UTF8Reject uint8 = 12
)

// StreamConfig 配置流式 WebSocket 连接的参数。
type StreamConfig struct {
	Role         lab01_framing.Role
	ReadLimit    int64
	WriteBufSize int
	OnPing       func(payload []byte) error
	OnPong       func(payload []byte)
}

// 哨兵错误集合。
var (
	ErrNotImplemented     = errors.New("lab05_streaming: not implemented")
	ErrProtocol           = errors.New("lab05_streaming: protocol error")
	ErrInvalidUTF8        = errors.New("lab05_streaming: invalid utf-8 payload")
	ErrMessageTooBig      = errors.New("lab05_streaming: message exceeds read limit")
	ErrConnClosed         = errors.New("lab05_streaming: connection closed")
	ErrInvalidMessageType = errors.New("lab05_streaming: message opcode must be text or binary")
	ErrWriterActive       = errors.New("lab05_streaming: previous message writer is not closed")
	ErrReaderActive       = errors.New("lab05_streaming: previous message reader is not drained")
)

// UTF8ClassTable 将任意输入字节 (0x00..0xFF) 映射到 0..11 共 12 个等价类（Bjoern Hoehrmann UTF-8 DFA）。
// 提供查表常量以避免手工抄写魔数；状态机驱动逻辑由你在 utf8.go 中实现。
var UTF8ClassTable = [256]uint8{
	// 0x00..0x7F: ASCII (class 0)
	0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0,
	0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0,
	0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0,
	0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0,
	0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0,
	0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0,
	0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0,
	0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0,
	// 0x80..0x8F: continuation low (class 1)
	1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1,
	// 0x90..0x9F: continuation mid (class 9)
	9, 9, 9, 9, 9, 9, 9, 9, 9, 9, 9, 9, 9, 9, 9, 9,
	// 0xA0..0xBF: continuation high (class 7)
	7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7,
	7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7, 7,
	// 0xC0..0xC1 invalid (8), 0xC2..0xDF 2-byte lead (2)
	8, 8, 2, 2, 2, 2, 2, 2, 2, 2, 2, 2, 2, 2, 2, 2,
	2, 2, 2, 2, 2, 2, 2, 2, 2, 2, 2, 2, 2, 2, 2, 2,
	// 0xE0 (10), 0xE1..0xEC (3), 0xED (4), 0xEE..0xEF (3)
	10, 3, 3, 3, 3, 3, 3, 3, 3, 3, 3, 3, 3, 4, 3, 3,
	// 0xF0 (11), 0xF1..0xF3 (6), 0xF4 (5), 0xF5..0xFF invalid (8)
	11, 6, 6, 6, 5, 8, 8, 8, 8, 8, 8, 8, 8, 8, 8, 8,
}

// UTF8StateTable 定义 9 个状态 × 12 个字节类的确定性转移表（每行偏移 12）。
// 转移公式：nextState = UTF8StateTable[state + UTF8ClassTable[b]]。
var UTF8StateTable = [108]uint8{
	0, 12, 24, 36, 60, 96, 84, 12, 12, 12, 48, 72, // state 0: Accept
	12, 12, 12, 12, 12, 12, 12, 12, 12, 12, 12, 12, // state 12: Reject
	12, 0, 12, 12, 12, 12, 12, 0, 12, 0, 12, 12, // state 24: 1 continuation left
	12, 24, 12, 12, 12, 12, 12, 24, 12, 24, 12, 12, // state 36: 2 continuations left
	12, 12, 12, 12, 12, 12, 12, 24, 12, 12, 12, 12, // state 48: after 0xE0
	12, 24, 12, 12, 12, 12, 12, 12, 12, 24, 12, 12, // state 60: after 0xED (no surrogates)
	12, 12, 12, 12, 12, 12, 12, 36, 12, 36, 12, 12, // state 72: after 0xF0 (no overlong)
	12, 36, 12, 12, 12, 12, 12, 36, 12, 36, 12, 12, // state 84: after 0xF1..0xF3
	12, 36, 12, 12, 12, 12, 12, 12, 12, 12, 12, 12, // state 96: after 0xF4 (<= U+10FFFF)
}
