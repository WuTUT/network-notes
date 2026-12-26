package step06_rsa

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"math/big"
	"testing"
)

// TestModInverse 验收 Step 6.1：手写扩展欧几里得算法求模反元素，与标准库 big.Int.ModInverse 对拍。
// 运行命令：go test -v ./crypto/step06_rsa -run TestModInverse
func TestModInverse(t *testing.T) {
	cases := []struct {
		name    string
		e       *big.Int
		m       *big.Int
		wantErr bool
	}{
		{
			name: "文档经典例子 17^-1 mod 3120 = 2753",
			e:    big.NewInt(17),
			m:    big.NewInt(3120),
		},
		{
			name: "小素数模数 3^-1 mod 11 = 4",
			e:    big.NewInt(3),
			m:    big.NewInt(11),
		},
		{
			name:    "不互质无逆元 gcd(6, 9) = 3",
			e:       big.NewInt(6),
			m:       big.NewInt(9),
			wantErr: true,
		},
		{
			name: "真实大数场景 e=65537",
			e:    big.NewInt(65537),
			m:    new(big.Int).Mul(big.NewInt(1000000007-1), big.NewInt(1000000009-1)),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			eOrig := new(big.Int).Set(tc.e)
			mOrig := new(big.Int).Set(tc.m)

			got, err := ModInverse(tc.e, tc.m)
			if tc.wantErr {
				if !errors.Is(err, ErrNoModInverse) {
					t.Fatalf("expected ErrNoModInverse, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatalf("ModInverse unexpected error: %v", err)
			}

			want := new(big.Int).ModInverse(eOrig, mOrig)
			if got == nil || got.Cmp(want) != 0 {
				t.Fatalf("ModInverse(%v, %v) = %v, want %v", eOrig, mOrig, got, want)
			}
			if tc.e.Cmp(eOrig) != 0 || tc.m.Cmp(mOrig) != 0 {
				t.Fatalf("ModInverse 不应原地修改传入的 *big.Int")
			}
		})
	}
}

// TestTextbookRSA 验收 Step 6.2：小素数手算验证 + 1024-bit 大素数教科书 RSA 加解密。
// 运行命令：go test -v ./crypto/step06_rsa -run TestTextbookRSA
func TestTextbookRSA(t *testing.T) {
	// 1. 文档手算例子：p=61, q=53, e=17 => n=3233, d=2753, m=65 => c=2790
	kp, err := GenerateKeyPair(big.NewInt(61), big.NewInt(53), big.NewInt(17))
	if err != nil {
		t.Fatalf("GenerateKeyPair failed: %v", err)
	}
	if kp.Public.N.Cmp(big.NewInt(3233)) != 0 || kp.Private.D.Cmp(big.NewInt(2753)) != 0 {
		t.Fatalf("key mismatch: N=%v (want 3233), D=%v (want 2753)", kp.Public.N, kp.Private.D)
	}

	c, err := EncryptTextbook(kp.Public, big.NewInt(65))
	if err != nil {
		t.Fatalf("EncryptTextbook failed: %v", err)
	}
	if c.Cmp(big.NewInt(2790)) != 0 {
		t.Fatalf("ciphertext = %v, want 2790", c)
	}

	m, err := DecryptTextbook(kp.Private, c)
	if err != nil {
		t.Fatalf("DecryptTextbook failed: %v", err)
	}
	if m.Cmp(big.NewInt(65)) != 0 {
		t.Fatalf("decrypted = %v, want 65", m)
	}

	// 2. 边界校验：m >= N 应报错
	if _, err := EncryptTextbook(kp.Public, big.NewInt(3233)); !errors.Is(err, ErrMessageOutOfRange) {
		t.Fatalf("m >= N 应返回 ErrMessageOutOfRange, got %v", err)
	}

	// 3. 1024-bit 随机大素数实测
	p, err := rand.Prime(rand.Reader, 512)
	if err != nil {
		t.Fatal(err)
	}
	q, err := rand.Prime(rand.Reader, 512)
	if err != nil {
		t.Fatal(err)
	}
	bigKP, err := GenerateKeyPair(p, q, big.NewInt(65537))
	if err != nil {
		t.Fatalf("1024-bit GenerateKeyPair failed: %v", err)
	}
	secret := new(big.Int).SetBytes([]byte("hello-netlabs-rsa-secret"))
	ct, err := EncryptTextbook(bigKP.Public, secret)
	if err != nil {
		t.Fatalf("1024-bit EncryptTextbook failed: %v", err)
	}
	pt, err := DecryptTextbook(bigKP.Private, ct)
	if err != nil {
		t.Fatalf("1024-bit DecryptTextbook failed: %v", err)
	}
	if pt.Cmp(secret) != 0 {
		t.Fatalf("1024-bit decrypted = %q, want %q", pt.Bytes(), secret.Bytes())
	}
}

// TestTextbookRSASignAndMalleability 验收 Step 6.3：先 Hash 再签名 + 亲手复现教科书 RSA 乘法延展性攻击！
// 运行命令：go test -v ./crypto/step06_rsa -run TestTextbookRSASignAndMalleability
func TestTextbookRSASignAndMalleability(t *testing.T) {
	p, err := rand.Prime(rand.Reader, 512)
	if err != nil {
		t.Fatal(err)
	}
	q, err := rand.Prime(rand.Reader, 512)
	if err != nil {
		t.Fatal(err)
	}
	kp, err := GenerateKeyPair(p, q, big.NewInt(65537))
	if err != nil {
		t.Fatal(err)
	}

	// 1. 签名与验签
	msg := []byte("I am server example.com, my DH pubkey is 0xdeadbeef")
	sig, err := SignHash(kp.Private, msg)
	if err != nil {
		t.Fatalf("SignHash failed: %v", err)
	}
	if !VerifyHash(kp.Public, msg, sig) {
		t.Fatalf("VerifyHash 应该通过合法签名")
	}
	if VerifyHash(kp.Public, []byte("tampered message"), sig) {
		t.Fatalf("VerifyHash 不应通过被篡改的消息")
	}

	// 2. 复现教科书 RSA 乘法延展性攻击：把未知密文中的金额无密钥精准翻 10 倍！
	originalAmount := big.NewInt(100)
	c, err := EncryptTextbook(kp.Public, originalAmount)
	if err != nil {
		t.Fatal(err)
	}

	forged := ForgeMultiplicativeCiphertext(kp.Public, c, big.NewInt(10))
	if forged == nil {
		t.Fatalf("ForgeMultiplicativeCiphertext returned nil")
	}
	decryptedAmount, err := DecryptTextbook(kp.Private, forged)
	if err != nil {
		t.Fatal(err)
	}
	if decryptedAmount.Cmp(big.NewInt(1000)) != 0 {
		t.Fatalf("篡改后解密金额 = %v, want 1000", decryptedAmount)
	}
	t.Logf("[教科书 RSA 延展性攻击成功] 原加密金额=%v ──► 无密钥乘因子 10 ──► 服务端解密得到=%v", originalAmount, decryptedAmount)
}

// TestStdlibRSAPSS 验收 Step 6.4：对接 Go 标准库 RSA-PSS 现代安全签名。
// 运行命令：go test -v ./crypto/step06_rsa -run TestStdlibRSAPSS
func TestStdlibRSAPSS(t *testing.T) {
	priv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	msg := []byte("TLS 1.3 CertificateVerify transcript hash")

	sig1, err := SignPSS(priv, msg)
	if err != nil {
		t.Fatalf("SignPSS #1 failed: %v", err)
	}
	sig2, err := SignPSS(priv, msg)
	if err != nil {
		t.Fatalf("SignPSS #2 failed: %v", err)
	}

	// RSA-PSS 含随机盐，两次对同一消息的签名结果应当不同
	if bytes.Equal(sig1, sig2) {
		t.Fatalf("RSA-PSS 对同一消息签两次结果不应完全相同（缺少随机盐）")
	}

	if err := VerifyPSS(&priv.PublicKey, msg, sig1); err != nil {
		t.Fatalf("VerifyPSS(sig1) failed: %v", err)
	}
	if err := VerifyPSS(&priv.PublicKey, msg, sig2); err != nil {
		t.Fatalf("VerifyPSS(sig2) failed: %v", err)
	}
	if err := VerifyPSS(&priv.PublicKey, []byte("wrong msg"), sig1); err == nil {
		t.Fatalf("VerifyPSS 对被篡改的消息不应返回 nil")
	}
}
