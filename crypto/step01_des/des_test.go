package step01_des

import (
	"crypto/des"
	"encoding/binary"
	"math/bits"
	"math/rand"
	"testing"
)

// TestPermute 验收 Step 1.1：1-based MSB-first 比特置换。
// 运行命令：go test -v ./crypto/step01_des -run TestPermute
func TestPermute(t *testing.T) {
	// 1. 极简 4-bit 例子：输入 0b1010（第1位=1, 第2位=0, 第3位=1, 第4位=0）
	// 按表 [4, 3, 2, 1] 倒序重排，应得到 0b0101 (0x5)
	got := Permute(0b1010, 4, []int{4, 3, 2, 1})
	if got != 0b0101 {
		t.Fatalf("Permute(0b1010, 4, [4,3,2,1]) = %04b, want 0101 (检查是否为 1-based 且 MSB-first)", got)
	}

	// 2. 扩展/截取测试：从 4-bit 0b1100 中挑出 [1, 4, 2, 1, 3]，应得到 0b10110 (0x16)
	got = Permute(0b1100, 4, []int{1, 4, 2, 1, 3})
	if got != 0b10110 {
		t.Fatalf("Permute(0b1100, 4, [1,4,2,1,3]) = %05b, want 10110", got)
	}

	// 3. 标准 IP 置换测试（经典样本）
	const plaintext = uint64(0x0123456789ABCDEF)
	const wantIP = uint64(0xCC00CCFFF0AAF0AA)
	ip := Permute(plaintext, 64, ipTable)
	if ip != wantIP {
		t.Fatalf("IP(0x%016X) = 0x%016X, want 0x%016X", plaintext, ip, wantIP)
	}

	// 4. 逆置换性质：FP(IP(x)) 必须精确还原为 x
	back := Permute(ip, 64, fpTable)
	if back != plaintext {
		t.Fatalf("FP(IP(x)) = 0x%016X, want 0x%016X", back, plaintext)
	}
}

// TestGenerateSubKeys 验收 Step 1.2：16 轮子密钥编排。
// 运行命令：go test -v ./crypto/step01_des -run TestGenerateSubKeys
func TestGenerateSubKeys(t *testing.T) {
	const key = uint64(0x133457799BBCDFF1)
	want := [16]uint64{
		0x1B02EFFC7072, // K1
		0x79AED9DBC9E5, // K2
		0x55FC8A42CF99, // K3
		0x72ADD6DB351D, // K4
		0x7CEC07EB53A8, // K5
		0x63A53E507B2F, // K6
		0xEC84B7F618BC, // K7
		0xF78A3AC13BFB, // K8
		0xE0DBEBEDE781, // K9
		0xB1F347BA464F, // K10
		0x215FD3DED386, // K11
		0x7571F59467E9, // K12
		0x97C5D1FABA41, // K13
		0x5F43B7F2E73A, // K14
		0xBF918D3D3F0A, // K15
		0xCB3D8B0E17F5, // K16
	}

	got := GenerateSubKeys(key)
	for i := 0; i < 16; i++ {
		if got[i] != want[i] {
			t.Fatalf("K%d = 0x%012X, want 0x%012X", i+1, got[i], want[i])
		}
	}

	// 验证奇偶校验位（每字节最低位）被忽略：翻转这 8 个 bit，生成的 16 轮子密钥必须完全一致！
	const parityMask = uint64(0x0101010101010101)
	gotFlippedParity := GenerateSubKeys(key ^ parityMask)
	if gotFlippedParity != got {
		t.Fatalf("翻转奇偶校验位后子密钥发生了变化，请检查 PC-1 是否正确处理了 64->56 位")
	}
}

// TestFeistelF 验收 Step 1.3：单轮轮函数 F(R, K)。
// 运行命令：go test -v ./crypto/step01_des -run TestFeistelF
func TestFeistelF(t *testing.T) {
	// 经典样本第 1 轮：R0 = 0xF0AAF0AA, K1 = 0x1B02EFFC7072
	// 中间参考值（方便你排查错在哪一步）：
	//   E(R0)     = 0x7A15557A1555
	//   E(R0)^K1  = 0x6117BA866527
	//   S(E^K1)   = 0x5C82B597
	//   P(S(...)) = 0x234AA9BB
	const r0 = uint32(0xF0AAF0AA)
	const k1 = uint64(0x1B02EFFC7072)
	const wantF = uint32(0x234AA9BB)

	got := FeistelF(r0, k1)
	if got != wantF {
		t.Fatalf("FeistelF(0x%08X, 0x%012X) = 0x%08X, want 0x%08X", r0, k1, got, wantF)
	}
}

// TestEncryptDecrypt 验收 Step 1.4：完整单块加解密（含与 Go 标准库 crypto/des 对拍）。
// 运行命令：go test -v ./crypto/step01_des -run TestEncryptDecrypt
func TestEncryptDecrypt(t *testing.T) {
	// 1. 经典测试向量
	const (
		key        = uint64(0x133457799BBCDFF1)
		plaintext  = uint64(0x0123456789ABCDEF)
		ciphertext = uint64(0x85E813540F0AB405)
	)

	gotCipher := EncryptBlock(plaintext, key)
	if gotCipher != ciphertext {
		t.Fatalf("EncryptBlock(0x%016X, 0x%016X) = 0x%016X, want 0x%016X", plaintext, key, gotCipher, ciphertext)
	}

	gotPlain := DecryptBlock(ciphertext, key)
	if gotPlain != plaintext {
		t.Fatalf("DecryptBlock(0x%016X, 0x%016X) = 0x%016X, want 0x%016X", ciphertext, key, gotPlain, plaintext)
	}

	// 2. 随机 100 组数据，直接与 Go 标准库 crypto/des 对拍
	rng := rand.New(rand.NewSource(42))
	for i := 0; i < 100; i++ {
		k := rng.Uint64()
		m := rng.Uint64()

		var kb, mb, stdOut [8]byte
		binary.BigEndian.PutUint64(kb[:], k)
		binary.BigEndian.PutUint64(mb[:], m)

		block, err := des.NewCipher(kb[:])
		if err != nil {
			t.Fatalf("stdlib des.NewCipher failed: %v", err)
		}
		block.Encrypt(stdOut[:], mb[:])
		want := binary.BigEndian.Uint64(stdOut[:])

		got := EncryptBlock(m, k)
		if got != want {
			t.Fatalf("[case %d] EncryptBlock(0x%016X, 0x%016X) = 0x%016X, stdlib want 0x%016X", i, m, k, got, want)
		}

		dec := DecryptBlock(got, k)
		if dec != m {
			t.Fatalf("[case %d] DecryptBlock(0x%016X, 0x%016X) = 0x%016X, want original 0x%016X", i, got, k, dec, m)
		}
	}
}

// TestAvalancheEffect 验收 Step 1.5：直观观察 DES 的雪崩效应（Avalanche Effect）。
// 运行命令：go test -v ./crypto/step01_des -run TestAvalancheEffect
func TestAvalancheEffect(t *testing.T) {
	const (
		key       = uint64(0x133457799BBCDFF1)
		plaintext = uint64(0x0123456789ABCDEF)
	)
	baseCipher := EncryptBlock(plaintext, key)

	// 1. 逐一翻转明文的 64 个 bit，观察密文翻转了多少 bit
	totalDiff := 0
	minDiff, maxDiff := 64, 0
	for bit := 0; bit < 64; bit++ {
		flipped := plaintext ^ (uint64(1) << uint(bit))
		c := EncryptBlock(flipped, key)
		diff := bits.OnesCount64(baseCipher ^ c)
		totalDiff += diff
		if diff < minDiff {
			minDiff = diff
		}
		if diff > maxDiff {
			maxDiff = diff
		}
	}
	avgDiff := float64(totalDiff) / 64.0
	t.Logf("[明文翻转 1 bit] 密文翻转比特数：平均 = %.2f / 64 (%.1f%%)，最小 = %d，最大 = %d",
		avgDiff, avgDiff/64.0*100, minDiff, maxDiff)
	if avgDiff < 28.0 || avgDiff > 36.0 {
		t.Fatalf("明文雪崩效应均值 %.2f 偏离理论值 32 过多，请检查加解密实现", avgDiff)
	}

	// 2. 逐一翻转密钥的 56 个有效 bit（跳过每字节最低位的奇偶校验位）
	keyDiffTotal, effectiveBits := 0, 0
	for bit := 0; bit < 64; bit++ {
		if bit%8 == 0 {
			// bit 0, 8, 16, ..., 56 是每字节最低位（奇偶校验位），DES 会忽略它们
			continue
		}
		effectiveBits++
		flippedKey := key ^ (uint64(1) << uint(bit))
		c := EncryptBlock(plaintext, flippedKey)
		keyDiffTotal += bits.OnesCount64(baseCipher ^ c)
	}
	avgKeyDiff := float64(keyDiffTotal) / float64(effectiveBits)
	t.Logf("[密钥翻转 1 个有效 bit] 密文翻转比特数：平均 = %.2f / 64 (%.1f%%)",
		avgKeyDiff, avgKeyDiff/64.0*100)
	if avgKeyDiff < 28.0 || avgKeyDiff > 36.0 {
		t.Fatalf("密钥雪崩效应均值 %.2f 偏离理论值 32 过多", avgKeyDiff)
	}
}
