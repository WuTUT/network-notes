package step05_dh

import (
	"bytes"
	"encoding/hex"
	"errors"
	"math/big"
	"testing"

	"network-labs/crypto/step04_aead"
)

// TestModExp 验收 Step 5.1：手写平方-乘快速模幂，与 Go 标准库 big.Int.Exp 对拍。
// 运行命令：go test -v ./crypto/step05_dh -run TestModExp
func TestModExp(t *testing.T) {
	cases := []struct {
		name string
		base *big.Int
		exp  *big.Int
		mod  *big.Int
	}{
		{
			name: "文档小例子 5^6 mod 23 = 8",
			base: big.NewInt(5),
			exp:  big.NewInt(6),
			mod:  big.NewInt(23),
		},
		{
			name: "文档小例子 5^15 mod 23 = 19",
			base: big.NewInt(5),
			exp:  big.NewInt(15),
			mod:  big.NewInt(23),
		},
		{
			name: "边界：指数为 0",
			base: big.NewInt(12345),
			exp:  big.NewInt(0),
			mod:  big.NewInt(97),
		},
		{
			name: "边界：模数为 1",
			base: big.NewInt(12345),
			exp:  big.NewInt(6789),
			mod:  big.NewInt(1),
		},
		{
			name: "2048-bit RFC3526 Group 14 大数快速模幂",
			base: big.NewInt(2),
			exp:  new(big.Int).Sub(RFC3526Group14().P, big.NewInt(123456789)),
			mod:  RFC3526Group14().P,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			bOrig := new(big.Int).Set(tc.base)
			eOrig := new(big.Int).Set(tc.exp)
			mOrig := new(big.Int).Set(tc.mod)

			got := ModExp(tc.base, tc.exp, tc.mod)
			want := new(big.Int).Exp(tc.base, tc.exp, tc.mod)

			if got == nil || got.Cmp(want) != 0 {
				t.Fatalf("ModExp(%v, %v, %v) = %v, want %v", bOrig, eOrig, mOrig, got, want)
			}
			if tc.base.Cmp(bOrig) != 0 || tc.exp.Cmp(eOrig) != 0 || tc.mod.Cmp(mOrig) != 0 {
				t.Fatalf("ModExp 不应原地修改传入的 *big.Int 参数")
			}
		})
	}
}

// TestDHKeyExchange 验收 Step 5.2：小素数手算验证 + 2048-bit RFC3526 真实密钥协商 + 非法公钥拦截。
// 运行命令：go test -v ./crypto/step05_dh -run TestDHKeyExchange
func TestDHKeyExchange(t *testing.T) {
	// 1. 文档中的小素数完整推演：p=23, g=5, a=6, b=15 => A=8, B=19, S=2
	toyParams := &DHParams{P: big.NewInt(23), G: big.NewInt(5)}
	aPriv, bPriv := big.NewInt(6), big.NewInt(15)
	aPub := ModExp(toyParams.G, aPriv, toyParams.P)
	bPub := ModExp(toyParams.G, bPriv, toyParams.P)
	if aPub == nil || aPub.Cmp(big.NewInt(8)) != 0 {
		t.Fatalf("toy A = %v, want 8", aPub)
	}
	if bPub == nil || bPub.Cmp(big.NewInt(19)) != 0 {
		t.Fatalf("toy B = %v, want 19", bPub)
	}

	sAlice, err := ComputeSharedSecret(toyParams, aPriv, bPub)
	if err != nil {
		t.Fatalf("Alice ComputeSharedSecret failed: %v", err)
	}
	sBob, err := ComputeSharedSecret(toyParams, bPriv, aPub)
	if err != nil {
		t.Fatalf("Bob ComputeSharedSecret failed: %v", err)
	}
	if sAlice.Cmp(big.NewInt(2)) != 0 || sBob.Cmp(big.NewInt(2)) != 0 {
		t.Fatalf("toy shared secret mismatch: Alice=%v, Bob=%v, want 2", sAlice, sBob)
	}

	// 2. 工业标准 2048-bit RFC3526 Group 14 随机密钥协商
	params := RFC3526Group14()
	alice, err := GenerateKeyPair(params)
	if err != nil {
		t.Fatalf("Alice GenerateKeyPair failed: %v", err)
	}
	bob, err := GenerateKeyPair(params)
	if err != nil {
		t.Fatalf("Bob GenerateKeyPair failed: %v", err)
	}
	if alice.Private.Cmp(bob.Private) == 0 {
		t.Fatalf("两次随机生成的私钥不应相同")
	}

	secretA, err := ComputeSharedSecret(params, alice.Private, bob.Public)
	if err != nil {
		t.Fatalf("Alice ComputeSharedSecret (2048-bit) failed: %v", err)
	}
	secretB, err := ComputeSharedSecret(params, bob.Private, alice.Public)
	if err != nil {
		t.Fatalf("Bob ComputeSharedSecret (2048-bit) failed: %v", err)
	}
	if secretA.Cmp(secretB) != 0 {
		t.Fatalf("2048-bit DH 共享秘密不一致！")
	}
	t.Logf("[2048-bit DH 协商成功] 共享秘密长度 = %d bits", secretA.BitLen())

	// 3. 安全检查：拦截恶意公钥（0、1、P-1、P）
	badPubs := []*big.Int{
		big.NewInt(0),
		big.NewInt(1),
		new(big.Int).Sub(params.P, big.NewInt(1)),
		new(big.Int).Set(params.P),
	}
	for _, bad := range badPubs {
		if _, err := ComputeSharedSecret(params, alice.Private, bad); !errors.Is(err, ErrInvalidPublicKey) {
			t.Fatalf("恶意公钥 %v 应返回 ErrInvalidPublicKey, got %v", bad, err)
		}
	}
}

// TestHKDF 验收 Step 5.3：与 RFC 5869 Appendix A.1 官方测试向量逐字节对拍。
// 运行命令：go test -v ./crypto/step05_dh -run TestHKDF
func TestHKDF(t *testing.T) {
	mustHex := func(s string) []byte {
		b, err := hex.DecodeString(s)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}

	// RFC 5869 Appendix A.1 (Basic test case with SHA-256)
	ikm := mustHex("0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b0b")
	salt := mustHex("000102030405060708090a0b0c")
	info := mustHex("f0f1f2f3f4f5f6f7f8f9")
	wantPRK := mustHex("077709362c2e32df0ddc3f0dc47bba6390b6c73bb50f9c3122ec844ad7c2b3e5")
	wantOKM := mustHex("3cb25f25faacd57a90434f64d0362f2a2d2d0a90cf1a5a4c5db02d56ecc4c5bf34007208d5b887185865")

	gotPRK := HKDFExtract(salt, ikm)
	if !bytes.Equal(gotPRK, wantPRK) {
		t.Fatalf("HKDFExtract mismatch\ngot:  %x\nwant: %x", gotPRK, wantPRK)
	}

	gotOKM, err := HKDFExpand(gotPRK, info, 42)
	if err != nil {
		t.Fatalf("HKDFExpand failed: %v", err)
	}
	if !bytes.Equal(gotOKM, wantOKM) {
		t.Fatalf("HKDFExpand mismatch\ngot:  %x\nwant: %x", gotOKM, wantOKM)
	}

	// 空 salt 应与 32 字节全 0 salt 等价
	if !bytes.Equal(HKDFExtract(nil, ikm), HKDFExtract(make([]byte, 32), ikm)) {
		t.Fatalf("HKDFExtract(nil, ikm) 应与 32 字节全 0 salt 结果一致")
	}

	// 非法长度校验
	if _, err := HKDFExpand(gotPRK, info, -1); !errors.Is(err, ErrInvalidLength) {
		t.Fatalf("length=-1 应返回 ErrInvalidLength, got %v", err)
	}
	if _, err := HKDFExpand(gotPRK, info, 255*32+1); !errors.Is(err, ErrInvalidLength) {
		t.Fatalf("length>255*32 应返回 ErrInvalidLength, got %v", err)
	}
}

// TestDHMITM 验收 Step 5.4：亲手复现对纯 DH + AES-GCM 信道的中间人（MITM）劫持与篡改！
// 运行命令：go test -v ./crypto/step05_dh -run TestDHMITM
func TestDHMITM(t *testing.T) {
	// 为了测试飞快，使用一个 128-bit 左右素数参数（或直接用 Group 14 也只需几毫秒）
	params := RFC3526Group14()
	alice, err := GenerateKeyPair(params)
	if err != nil {
		t.Fatal(err)
	}
	bob, err := GenerateKeyPair(params)
	if err != nil {
		t.Fatal(err)
	}
	eve, err := GenerateKeyPair(params)
	if err != nil {
		t.Fatal(err)
	}

	hkdfInfo := []byte("netlabs dh session key")
	nonce := []byte("12-byte-nonc")
	aliceMsg := []byte("pay=10&to=bob")
	evilMsg := []byte("pay=9999&to=eve")

	// 1. Eve 劫持了握手：Alice 实际收到的是 Eve.Public，Bob 收到的也是 Eve.Public
	aliceShared, err := ComputeSharedSecret(params, alice.Private, eve.Public)
	if err != nil {
		t.Fatal(err)
	}
	aliceKey, err := HKDFExpand(HKDFExtract(nil, aliceShared.Bytes()), hkdfInfo, 16)
	if err != nil {
		t.Fatal(err)
	}

	bobShared, err := ComputeSharedSecret(params, bob.Private, eve.Public)
	if err != nil {
		t.Fatal(err)
	}
	bobKey, err := HKDFExpand(HKDFExtract(nil, bobShared.Bytes()), hkdfInfo, 16)
	if err != nil {
		t.Fatal(err)
	}

	// 2. Alice 放心地用 AES-GCM 发出消息（以为只有 Bob 能解开）
	aliceCiphertext, err := step04_aead.SealAESGCM(aliceKey, nonce, aliceMsg, nil)
	if err != nil {
		t.Fatal(err)
	}

	// 3. Eve 在中间拦截、偷看、篡改并重新加密发给 Bob
	res, err := MITMAttack(params, alice.Public, bob.Public, eve, hkdfInfo, nonce, aliceCiphertext, evilMsg)
	if err != nil {
		t.Fatalf("MITMAttack failed: %v", err)
	}
	if !bytes.Equal(res.InterceptedPlain, aliceMsg) {
		t.Fatalf("Eve 截获的明文 = %q, want %q", res.InterceptedPlain, aliceMsg)
	}

	// 4. Bob 用自己的 AES-GCM 密钥解密，竟然 100% 通过认证校验，毫无察觉！
	bobReceived, err := step04_aead.OpenAESGCM(bobKey, nonce, res.TamperedCiphertext, nil)
	if err != nil {
		t.Fatalf("Bob 解密 Eve 重加密的密文失败（说明 MITM 没伪造成功）: %v", err)
	}
	if !bytes.Equal(bobReceived, evilMsg) {
		t.Fatalf("Bob 收到 = %q, want %q", bobReceived, evilMsg)
	}

	t.Logf("[MITM 攻击成功] Alice 发送 %q ──► Eve 窃听并篡改 ──► Bob 认证通过并收到 %q", aliceMsg, bobReceived)
}
