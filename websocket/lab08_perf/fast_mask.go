package lab08_perf

// MaskBytesFast 使用 64-bit 字长批处理（每次异或 8 字节）加速 WebSocket XOR 掩码运算。
// 必须与 MaskBytesNaive 逐字节等价，支持任意长度（含非 8 字节对齐尾部）以及原地/非原地变换。
func MaskBytesFast(key [4]byte, dst, src []byte) {
	panic(ErrNotImplemented)
}
