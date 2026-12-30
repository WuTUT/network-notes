package lab04_concurrency

import (
	"errors"
	"time"

	"network-labs/websocket/lab01_framing"
)

const (
	// DefaultSendQueueSize 是未指定队列容量时的默认有界发送队列长度。
	DefaultSendQueueSize = 64
)

// Message 表示在并发读写泵之间投递的完整 WebSocket 应用消息。
type Message struct {
	Opcode  lab01_framing.Opcode
	Payload []byte
}

// PeerConfig 配置并发会话 Peer 的背压队列、心跳探活与事件回调。
type PeerConfig struct {
	// SendQueueSize 限制出站异步发送队列的最大积压消息数（<= 0 时使用 DefaultSendQueueSize）。
	SendQueueSize int

	// PingInterval 控制主动发送 Ping 心跳的周期（<= 0 表示不启用主动心跳）。
	PingInterval time.Duration

	// PongTimeout 控制等待对端 Pong 响应的最长宽限期；超时未收到 Pong 即判定黑洞断链。
	// 若 PingInterval > 0 且 PongTimeout <= 0，默认取 PingInterval * 2。
	PongTimeout time.Duration

	// OnMessage 收到一条完整业务消息时在读泵协程中被串行调用（保证同一连接内消息严格保序）。
	OnMessage func(msg Message)

	// OnClose 连接彻底退出时的可选通知回调（最多触发一次）。
	OnClose func(err error)
}

// 哨兵错误集合：定义并发背压、心跳超时与流适配的可观测错误语义。
var (
	ErrNotImplemented        = errors.New("lab04_concurrency: not implemented")
	ErrSlowConsumer          = errors.New("lab04_concurrency: outbound send queue full (slow consumer)")
	ErrPeerClosed            = errors.New("lab04_concurrency: peer is closed")
	ErrHeartbeatTimeout      = errors.New("lab04_concurrency: peer heartbeat pong timeout")
	ErrUnexpectedTextMessage = errors.New("lab04_concurrency: binary stream received text message")
)
