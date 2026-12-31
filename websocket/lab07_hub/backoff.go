package lab07_hub

import (
	"math"
	"math/rand/v2"
	"time"
)

// Backoff 实现带随机抖动（Jitter）的指数退避计算器，用于客户端断线重连时打散惊群风暴。
type Backoff struct {
	cfg ReconnectConfig
	rng func() float64
	k   int
}

// NewBackoff 创建退避计算器；rng 为可选的 [0.0, 1.0) 随机函数（nil 时默认使用 math/rand/v2）。
func NewBackoff(cfg ReconnectConfig, rng func() float64) *Backoff {
	backoff := &Backoff{
		cfg: cfg,
		rng: rng,
	}
	if backoff.rng == nil {
		backoff.rng = rand.Float64
	}
	return backoff
}

// Next 计算下一次重连等待时长；若超过 MaxAttempts 返回 (0, false)。
func (b *Backoff) Next() (time.Duration, bool) {
	if b.cfg.MaxAttempts > 0 && b.k >= b.cfg.MaxAttempts {
		return 0, false
	}
	base := b.cfg.BaseDelay
	multiplier := b.cfg.Multiplier
	if multiplier <= 1 {
		multiplier = 2.0
	}
	raw := float64(base) * math.Pow(multiplier, float64(b.k))
	if b.cfg.MaxDelay > 0 && raw > float64(b.cfg.MaxDelay) {
		raw = float64(b.cfg.MaxDelay)
	}
	factor := 1.0
	jr := b.cfg.JitterRatio
	if jr > 1 {
		jr = 1
	}
	if jr > 0 {
		offset := b.rng()*2 - 1.0
		factor = 1 + offset*jr
	}
	delay := time.Duration(raw * factor)
	if delay < 0 {
		delay = 0
	}
	b.k += 1
	return delay, true
}

// Reset 在重连成功后重置退避计数回初始状态。
func (b *Backoff) Reset() {
	b.k = 0
}
