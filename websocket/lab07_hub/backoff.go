package lab07_hub

import "time"

// Backoff 实现带随机抖动（Jitter）的指数退避计算器，用于客户端断线重连时打散惊群风暴。
type Backoff struct{}

// NewBackoff 创建退避计算器；rng 为可选的 [0.0, 1.0) 随机函数（nil 时默认使用 math/rand/v2）。
func NewBackoff(cfg ReconnectConfig, rng func() float64) *Backoff {
	panic(ErrNotImplemented)
}

// Next 计算下一次重连等待时长；若超过 MaxAttempts 返回 (0, false)。
func (b *Backoff) Next() (time.Duration, bool) {
	panic(ErrNotImplemented)
}

// Reset 在重连成功后重置退避计数回初始状态。
func (b *Backoff) Reset() {
	panic(ErrNotImplemented)
}
