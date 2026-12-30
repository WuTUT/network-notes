package lab07_hub

import (
	"errors"
	"time"
)

const (
	DefaultMaxClients    = 10000
	DefaultSendQueueSize = 32
)

// HubConfig 配置多房间发布-订阅广播网关的连接上限与单连接参数。
type HubConfig struct {
	MaxClients    int           // <= 0 时使用 DefaultMaxClients
	SendQueueSize int           // 传递给每个 Peer 的有界发送队列长度（<= 0 时用 DefaultSendQueueSize）
	PingInterval  time.Duration // 可选心跳周期
	PongTimeout   time.Duration // 可选 Pong 超时
}

// HubStats 暴露网关的实时观测指标。
type HubStats struct {
	Clients     int   // 当前在线注册的客户端总数
	Rooms       int   // 当前非空活跃房间数
	EvictedSlow int64 // 累计因背压（ErrSlowConsumer）被自动摘除的慢消费者次数
}

// ReconnectConfig 配置客户端指数退避与随机抖动（Jitter）重连策略，用于防御服务端重启时的惊群风暴。
type ReconnectConfig struct {
	BaseDelay   time.Duration // 初始退避间隔（例如 100ms）
	MaxDelay    time.Duration // 退避上限（例如 30s）
	Multiplier  float64       // 指数倍率（<= 1 时默认 2.0）
	JitterRatio float64       // 抖动比例，范围 [0, 1]，例如 0.2 表示在 ±20% 区间内随机偏移
	MaxAttempts int           // 最大重试次数（<= 0 表示无限重试）
}

// 哨兵错误集合。
var (
	ErrNotImplemented    = errors.New("lab07_hub: not implemented")
	ErrHubDraining       = errors.New("lab07_hub: hub is draining and rejects new clients")
	ErrMaxClientsReached = errors.New("lab07_hub: max clients limit reached")
	ErrClientNotFound    = errors.New("lab07_hub: client not registered")
	ErrDuplicateClient   = errors.New("lab07_hub: client id already registered")
)
