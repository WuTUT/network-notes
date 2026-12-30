package lab08_perf

import "errors"

const (
	// DefaultPoolBufSize 是 sync.Pool 中复用的默认单块缓冲区大小（4 KiB）。
	DefaultPoolBufSize = 4096
)

var (
	ErrNotImplemented = errors.New("lab08_perf: not implemented")
)

// MaskBytesNaive 是逐字节 XOR 掩码的参考基线实现，
// 用于在 perf_test.go 中与你的 MaskBytesFast 做正确性对拍和 A/B 吞吐基准对比。
func MaskBytesNaive(key [4]byte, dst, src []byte) {
	for i := range src {
		dst[i] = src[i] ^ key[i&3]
	}
}
