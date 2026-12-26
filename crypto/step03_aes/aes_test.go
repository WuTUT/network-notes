package step03_aes

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"math/rand"
	"testing"

	"network-labs/crypto/step02_modes"
)

// TestAddRoundKey 验收积木 3.1：第 0 轮 明文 ^ K0（FIPS 197 Appendix B 样本）。
func TestAddRoundKey(t *testing.T) {
	s := State{
		0x32, 0x43, 0xf6, 0xa8,
		0x88, 0x5a, 0x30, 0x8d,
		0x31, 0x31, 0x98, 0xa2,
		0xe0, 0x37, 0x07, 0x34,
	}
	k0 := [16]byte{
		0x2b, 0x7e, 0x15, 0x16,
		0x28, 0xae, 0xd2, 0xa6,
		0xab, 0xf7, 0x15, 0x88,
		0x09, 0xcf, 0x4f, 0x3c,
	}
	want := State{
		0x19, 0x3d, 0xe3, 0xbe,
		0xa0, 0xf4, 0xe2, 0x2b,
		0x9a, 0xc6, 0x8d, 0x2a,
		0xe9, 0xf8, 0x48, 0x08,
	}

	s.AddRoundKey(k0)
	if s != want {
		t.Fatalf("AddRoundKey got  %x\nwant %x", s, want)
	}
}

// TestSubBytes 验收积木 3.2：第 1 轮 SubBytes。
func TestSubBytes(t *testing.T) {
	s := State{
		0x19, 0x3d, 0xe3, 0xbe,
		0xa0, 0xf4, 0xe2, 0x2b,
		0x9a, 0xc6, 0x8d, 0x2a,
		0xe9, 0xf8, 0x48, 0x08,
	}
	want := State{
		0xd4, 0x27, 0x11, 0xae,
		0xe0, 0xbf, 0x98, 0xf1,
		0xb8, 0xb4, 0x5d, 0xe5,
		0x1e, 0x41, 0x52, 0x30,
	}

	s.SubBytes()
	if s != want {
		t.Fatalf("SubBytes got  %x\nwant %x", s, want)
	}
}

// TestShiftRows 验收积木 3.3：第 1 轮 ShiftRows。
func TestShiftRows(t *testing.T) {
	s := State{
		0xd4, 0x27, 0x11, 0xae,
		0xe0, 0xbf, 0x98, 0xf1,
		0xb8, 0xb4, 0x5d, 0xe5,
		0x1e, 0x41, 0x52, 0x30,
	}
	want := State{
		0xd4, 0xbf, 0x5d, 0x30,
		0xe0, 0xb4, 0x52, 0xae,
		0xb8, 0x41, 0x11, 0xf1,
		0x1e, 0x27, 0x98, 0xe5,
	}

	s.ShiftRows()
	if s != want {
		t.Fatalf("ShiftRows got  %x\nwant %x", s, want)
	}
}

// TestMixColumns 验收积木 3.4：xtime 与第 1 轮 MixColumns。
func TestMixColumns(t *testing.T) {
	// 先测单个字节的 xtime（乘 2）：不溢出 vs 溢出异或 0x1b
	if got := xtime(0x57); got != 0xae {
		t.Fatalf("xtime(0x57) = 0x%02x, want 0xae", got)
	}
	if got := xtime(0xd4); got != 0xb3 {
		t.Fatalf("xtime(0xd4) = 0x%02x, want 0xb3", got)
	}

	// 再测整块 4x4 矩阵的 MixColumns
	s := State{
		0xd4, 0xbf, 0x5d, 0x30,
		0xe0, 0xb4, 0x52, 0xae,
		0xb8, 0x41, 0x11, 0xf1,
		0x1e, 0x27, 0x98, 0xe5,
	}
	want := State{
		0x04, 0x66, 0x81, 0xe5,
		0xe0, 0xcb, 0x19, 0x9a,
		0x48, 0xf8, 0xd3, 0x7a,
		0x28, 0x06, 0x26, 0x4c,
	}

	s.MixColumns()
	if s != want {
		t.Fatalf("MixColumns\ngot:  %x\nwant: %x", s, want)
	}
}

// TestKeyExpansion 验收积木 3.5：11 轮子密钥扩展（核对 K0、K1、K10）。
func TestKeyExpansion(t *testing.T) {
	key := []byte{
		0x2b, 0x7e, 0x15, 0x16,
		0x28, 0xae, 0xd2, 0xa6,
		0xab, 0xf7, 0x15, 0x88,
		0x09, 0xcf, 0x4f, 0x3c,
	}
	wantK1 := [16]byte{
		0xa0, 0xfa, 0xfe, 0x17,
		0x88, 0x54, 0x2c, 0xb1,
		0x23, 0xa3, 0x39, 0x39,
		0x2a, 0x6c, 0x76, 0x05,
	}
	wantK10 := [16]byte{
		0xd0, 0x14, 0xf9, 0xa8,
		0xc9, 0xee, 0x25, 0x89,
		0xe1, 0x3f, 0x0c, 0xc8,
		0xb6, 0x63, 0x0c, 0xa6,
	}

	rks := generateRoundKeys(key)
	if !bytes.Equal(rks[0][:], key) {
		t.Fatalf("K0 got %x, want %x", rks[0], key)
	}
	if rks[1] != wantK1 {
		t.Fatalf("K1 got %x, want %x", rks[1], wantK1)
	}
	if rks[10] != wantK10 {
		t.Fatalf("K10 got %x, want %x", rks[10], wantK10)
	}
}

// TestEncryptBlock 验收完整 AES-128 单块加密（FIPS 197 官方向量 + 100 组随机数据与 Go 标准库 crypto/aes 对拍）。
func TestEncryptBlock(t *testing.T) {
	key := []byte{
		0x2b, 0x7e, 0x15, 0x16,
		0x28, 0xae, 0xd2, 0xa6,
		0xab, 0xf7, 0x15, 0x88,
		0x09, 0xcf, 0x4f, 0x3c,
	}
	pt := []byte{
		0x32, 0x43, 0xf6, 0xa8,
		0x88, 0x5a, 0x30, 0x8d,
		0x31, 0x31, 0x98, 0xa2,
		0xe0, 0x37, 0x07, 0x34,
	}
	wantCT := []byte{
		0x39, 0x25, 0x84, 0x1d,
		0x02, 0xdc, 0x09, 0xfb,
		0xdc, 0x11, 0x85, 0x97,
		0x19, 0x6a, 0x0b, 0x32,
	}

	c, err := NewAES128(key)
	if err != nil {
		t.Fatal(err)
	}
	gotCT := make([]byte, 16)
	c.EncryptBlock(gotCT, pt)
	if !bytes.Equal(gotCT, wantCT) {
		t.Fatalf("FIPS 197 EncryptBlock\ngot:  %x\nwant: %x", gotCT, wantCT)
	}

	// 随机 100 组与 Go 标准库 crypto/aes 对拍
	rng := rand.New(rand.NewSource(2026))
	for i := 0; i < 100; i++ {
		var k, m, got, want [16]byte
		rng.Read(k[:])
		rng.Read(m[:])

		myAES, err := NewAES128(k[:])
		if err != nil {
			t.Fatal(err)
		}
		myAES.EncryptBlock(got[:], m[:])

		stdAES, _ := aes.NewCipher(k[:])
		stdAES.Encrypt(want[:], m[:])

		if got != want {
			t.Fatalf("[case %d] EncryptBlock mismatch\ngot:  %x\nwant: %x", i, got, want)
		}
	}
}

// TestAESWithStep2CTR 终极联动验收：
// 把你刚手写的 AES-128 塞进你 Step 2 手写的 CryptCTR，拼出 100% 纯手工 AES-128-CTR，
// 直接与 Go 标准库 crypto/aes + cipher.NewCTR 逐字节对拍！
func TestAESWithStep2CTR(t *testing.T) {
	key := []byte("netstack-aes128!") // 16 字节
	iv := []byte{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0xFF, 0xFE}
	msg := []byte("100% hand-written AES-128 + hand-written CTR mode, zero stdlib crypto!")

	myAES, err := NewAES128(key)
	if err != nil {
		t.Fatal(err)
	}

	// 1. 加密（注意：*AES128 隐式满足 step02_modes.BlockCipher，零 Adapter！）
	gotCT, err := step02_modes.CryptCTR(myAES, iv, msg)
	if err != nil {
		t.Fatalf("CryptCTR encrypt failed: %v", err)
	}

	// 2. 与 Go 标准库 crypto/aes + cipher.NewCTR 对拍
	stdAES, _ := aes.NewCipher(key)
	wantCT := make([]byte, len(msg))
	cipher.NewCTR(stdAES, iv).XORKeyStream(wantCT, msg)
	if !bytes.Equal(gotCT, wantCT) {
		t.Fatalf("Hand-written AES-128-CTR mismatch!\ngot:  %x\nwant: %x", gotCT, wantCT)
	}

	// 3. 解密往返验证（CTR 解密只需要 EncryptBlock！）
	gotPT, err := step02_modes.CryptCTR(myAES, iv, gotCT)
	if err != nil {
		t.Fatalf("CryptCTR decrypt failed: %v", err)
	}
	if !bytes.Equal(gotPT, msg) {
		t.Fatalf("CryptCTR decrypt got %q, want %q", gotPT, msg)
	}
	t.Logf("[联动成功] 100%% 纯手写 AES-128-CTR 与 Go 标准库完全一致！密文: %x", gotCT)
}
