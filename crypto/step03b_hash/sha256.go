package step03b_hash

import (
	"bytes"
	"encoding/binary"
	"math/bits"
	"slices"
)

// 本文件定义了 Step 3b（手写 SHA-256 + 长度扩展攻击）的核心函数契约。
// 请结合 README.md 的 5 个微步骤（3b.1 ~ 3b.5）逐个实现并验收。

// Pad 对任意长度消息 msg 进行 SHA-256 填充，返回长度为 64 字节整数倍的新切片（不修改原 msg）：
// 末尾追加 0x80 + 若干 0x00 + 8 字节大端原始比特长度 uint64(len(msg))*8。
//
// 验收命令：go test -v ./crypto/step03b_hash -run TestPad
func Pad(msg []byte) []byte {
	rawLen := len(msg)
	paddingLen := -(rawLen + 1 + 8) & 63
	result := slices.Clone(msg)
	result = append(result, 0x80)
	result = append(result, bytes.Repeat([]byte{0x00}, paddingLen)...)
	lenData := [8]byte{}
	binary.BigEndian.PutUint64(lenData[:], uint64(rawLen)*8)
	result = append(result, lenData[:]...)
	return result
}

// ExpandBlock 将单个 64 字节块按大端拆成 16 个 uint32，并递推扩展为 64 个字 W[0..63]。
//
// 验收命令：go test -v ./crypto/step03b_hash -run TestExpandBlock
func th0f(x uint32) uint32 {
	return bits.RotateLeft32(x, -7) ^ bits.RotateLeft32(x, -18) ^ (x >> 3)
}

func th1f(x uint32) uint32 {
	return bits.RotateLeft32(x, -17) ^ bits.RotateLeft32(x, -19) ^ (x >> 10)
}

func ExpandBlock(block [64]byte) [64]uint32 {
	var result [64]uint32
	for i := range 16 {
		result[i] = binary.BigEndian.Uint32(block[i*4 : i*4+4])
	}
	for i := 16; i < 64; i++ {
		result[i] = result[i-16] + th0f(result[i-15]) + result[i-7] + th1f(result[i-2])
	}
	return result
}

// Compress 对单个 64 字节块执行 SHA-256 的 64 轮压缩与 Davies-Meyer 前馈加法，原地更新 state。
//
// 验收命令：go test -v ./crypto/step03b_hash -run TestCompress
func r0a(x uint32) uint32 {
	return bits.RotateLeft32(x, -2) ^ bits.RotateLeft32(x, -13) ^ bits.RotateLeft32(x, -22)
}
func r1e(x uint32) uint32 {
	return bits.RotateLeft32(x, -6) ^ bits.RotateLeft32(x, -11) ^ bits.RotateLeft32(x, -25)
}

func Compress(state *[8]uint32, block [64]byte) {
	exblock := ExpandBlock(block)
	a, b, c, d, e, f, g, h := state[0], state[1], state[2], state[3], state[4], state[5], state[6], state[7]
	for i := range 64 {
		temp1 := h + r1e(e) + ((e & f) ^ (^e & g)) + roundK[i] + exblock[i]
		temp2 := r0a(a) + ((a & b) ^ (a & c) ^ (b & c))
		h = g
		g = f
		f = e
		e = d + temp1
		d = c
		c = b
		b = a
		a = temp1 + temp2
	}
	state[0] += a
	state[1] += b
	state[2] += c
	state[3] += d
	state[4] += e
	state[5] += f
	state[6] += g
	state[7] += h
}

// Sum256 计算任意长度消息 msg 的 SHA-256 摘要（32 字节）。
//
// 验收命令：go test -v ./crypto/step03b_hash -run TestSum256
func Sum256(msg []byte) [32]byte {
	var result [32]byte
	state := initH
	paddingMsg := Pad(msg)
	n := len(paddingMsg) / 64

	for i := range n {
		Compress(&state, [64]byte(paddingMsg[i*64:i*64+64]))
	}
	for i := range 8 {
		binary.BigEndian.PutUint32(result[i*4:i*4+4], state[i])
	}
	return result
}

// LengthExtensionAttack 复现对 SHA256(secretKey || origMsg) 的长度扩展攻击（攻击者不知道 secretKey）：
//   - origTag:      截获的原哈希 SHA256(secretKey || origMsg)
//   - origTotalLen: len(secretKey) + len(origMsg) 的字节总长度
//   - appendData:   攻击者想追加的恶意后缀（例如 "&role=admin"）
//
// 返回：
//   - forgedSuffix: 应拼接在 origMsg 后面的字节（即 origPad || appendData）
//   - forgedTag:    无需 secretKey 伪造出的合法哈希，满足 SHA256(secretKey || origMsg || forgedSuffix) == forgedTag
//
// 验收命令：go test -v ./crypto/step03b_hash -run TestLengthExtensionAttack
func LengthExtensionAttack(origTag [32]byte, origTotalLen int, appendData []byte) (forgedSuffix []byte, forgedTag [32]byte) {
	var state [8]uint32
	for i := range 8 {
		state[i] = binary.BigEndian.Uint32(origTag[i*4 : i*4+4])
	}
	origPadLen := -(origTotalLen + 1 + 8) & 63
	forgedSuffix = append(forgedSuffix, 0x80)
	forgedSuffix = append(forgedSuffix, bytes.Repeat([]byte{0x00}, origPadLen)...)
	lenData := [8]byte{}
	binary.BigEndian.PutUint64(lenData[:], uint64(origTotalLen)*8)
	forgedSuffix = append(forgedSuffix, lenData[:]...)
	forgedSuffix = append(forgedSuffix, appendData...)

	paddingAppend := Pad(appendData)
	realLen := len(forgedSuffix) + origTotalLen

	appendPadLen := len(paddingAppend)
	binary.BigEndian.PutUint64(paddingAppend[appendPadLen-8:appendPadLen], uint64(realLen)*8)
	n := appendPadLen / 64

	for i := range n {
		Compress(&state, [64]byte(paddingAppend[i*64:i*64+64]))
	}
	for i := range 8 {
		binary.BigEndian.PutUint32(forgedTag[i*4:i*4+4], state[i])
	}
	return
}
