package lab08_perf

import (
	"encoding/binary"
)

// MaskBytesFast 使用 64-bit 字长批处理（每次异或 8 字节）加速 WebSocket XOR 掩码运算。
// 必须与 MaskBytesNaive 逐字节等价，支持任意长度（含非 8 字节对齐尾部）以及原地/非原地变换。
func MaskBytesFast(key [4]byte, dst, src []byte) {

	k32 := binary.NativeEndian.Uint32(key[:])
	key64 := uint64(k32) | uint64(k32)<<32

	i := 0
	for ; i+8 <= len(src); i += 8 {
		binary.NativeEndian.PutUint64(dst[i:i+8], binary.NativeEndian.Uint64(src[i:i+8])^key64)
	}
	if len(src)-i >= 4 {
		binary.NativeEndian.PutUint32(dst[i:i+4], binary.NativeEndian.Uint32(src[i:i+4])^k32)
		i += 4
	}
	for ; i < len(src); i++ {
		dst[i] = src[i] ^ key[i&3]
	}
}
