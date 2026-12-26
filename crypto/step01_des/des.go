package step01_des

import "slices"

// 本文件定义了 Step 1 的核心函数契约。
// 请结合 README.md 的微步骤（1.1 ~ 1.4）逐个实现，每完成一个即可用 `go test -v ./crypto/step01_des -run <TestName>` 单独验收。

// Permute 按照 DES 的 1-based MSB-first 置换表对 input 的低 inputBits 位进行重排，
// 返回长度为 len(table) 位的整数（右对齐，高位置 0）。
//
// 验收命令：go test -v ./crypto/step01_des -run TestPermute
func Permute(input uint64, inputBits int, table []int) uint64 {
	result := uint64(0)
	for i := 0; i < len(table); i++ {
		result = (result << 1) | ((input >> (inputBits - table[i])) & 1)
	}
	return result
}

// GenerateSubKeys 从 64-bit 原始密钥（实际有效 56-bit）生成 16 轮 48-bit 子密钥（右对齐存于 uint64 低 48 位）。
//
// 验收命令：go test -v ./crypto/step01_des -run TestGenerateSubKeys
func GenerateSubKeys(key uint64) [16]uint64 {
	var subKeys [16]uint64
	const LenK = 28
	const MaxK = 0xFFFFFFF
	CD := Permute(key, 64, pc1Table)
	C := (CD >> LenK) & MaxK
	D := CD & MaxK
	for i := 0; i < 16; i++ {
		C = ((C << keyShifts[i]) | (C >> (LenK - keyShifts[i]))) & MaxK
		D = ((D << keyShifts[i]) | (D >> (LenK - keyShifts[i]))) & MaxK
		CD = (C << LenK) | D
		subKeys[i] = Permute(CD, 56, pc2Table)
	}
	return subKeys
}

// FeistelF 计算 DES 的单轮轮函数 F(R, K)：
// 输入 32-bit 右半块 r 和 48-bit 子密钥 subKey（低 48 位有效），输出 32-bit 混淆扩散后的结果。
//
// 验收命令：go test -v ./crypto/step01_des -run TestFeistelF
func FeistelF(r uint32, subKey uint64) uint32 {
	e := Permute(uint64(r), 32, eTable)
	x := e ^ subKey
	const LenCut = 6
	result := uint32(0)
	for i := 0; i < 8; i++ {
		chunk := (x >> (42 - LenCut*i)) & 0x3F
		row := ((chunk & (0x20)) >> 4) | (chunk & 0x1)
		col := (chunk >> 1) & 0xF
		// fmt.Printf("cur %v, sbotx %01x\n", i+1, sBoxes[i][row][col])
		result = (result << 4) | uint32(sBoxes[i][row][col])
	}
	return uint32(Permute(uint64(result), 32, pTable))
}

func desCore(block uint64, subKeys []uint64) uint64 {
	ip := Permute(block, 64, ipTable)
	L := uint32((ip >> 32) & 0xFFFFFFFF)
	R := uint32(ip & 0xFFFFFFFF)
	for i := 0; i < 16; i++ {
		L, R = R, L^(FeistelF(R, subKeys[i]))
	}
	preOut := (uint64(R) << 32) | uint64(L)
	return Permute(preOut, 64, fpTable)
}

// EncryptBlock 使用 64-bit 密钥 key 对单个 64-bit 明文分组 block 进行 DES 加密，返回 64-bit 密文。
//
// 验收命令：go test -v ./crypto/step01_des -run TestEncryptDecrypt
func EncryptBlock(block, key uint64) uint64 {
	subKeys := GenerateSubKeys(key)
	return desCore(block, subKeys[:])
}

// DecryptBlock 使用 64-bit 密钥 key 对单个 64-bit 密文分组 block 进行 DES 解密，返回 64-bit 明文。
//
// 验收命令：go test -v ./crypto/step01_des -run TestEncryptDecrypt
func DecryptBlock(block, key uint64) uint64 {
	subKeys := GenerateSubKeys(key)
	slices.Reverse(subKeys[:])
	return desCore(block, subKeys[:])
}
