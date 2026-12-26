package step04_aead

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"errors"
	"strings"
	"testing"

	"network-labs/crypto/step02_modes"
	"network-labs/crypto/step03_aes"
)

// TestCTRBitFlipping 验收 Step 4.1：在不掌握密钥的情况下，精准篡改你亲手加密的 AES-128-CTR 密文！
// 运行命令：go test -v ./crypto/step04_aead -run TestCTRBitFlipping
func TestCTRBitFlipping(t *testing.T) {
	key := []byte("bank-secret-key!") // 16 字节（攻击者完全不知道）
	iv := []byte("0123456789ABCDEF")  // 16 字节

	aesCipher, err := step03_aes.NewAES128(key)
	if err != nil {
		t.Fatal(err)
	}

	// 1. 合法用户发送一条转账指令（用你手写的 AES-128 + CTR 加密）
	original := []byte("pay=0010&to=alice")
	ciphertext, err := step02_modes.CryptCTR(aesCipher, iv, original)
	if err != nil {
		t.Fatal(err)
	}
	origCopy := append([]byte(nil), ciphertext...)

	// 2. 攻击者截获密文：不知道 key，但知道偏移 4..8 是 "0010"，想偷偷改成 "9990"
	tampered := TamperCTR(ciphertext, 4, []byte("0010"), []byte("9990"))
	if !bytes.Equal(ciphertext, origCopy) {
		t.Fatalf("TamperCTR 不应原地修改原始 ciphertext")
	}

	// 3. 银行服务端用原密钥正常解密，竟然毫无察觉地读出了被篡改的金额！
	decrypted, err := step02_modes.CryptCTR(aesCipher, iv, tampered)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("[CTR 比特翻转攻击成功] 原明文: %q  ──►  服务端解密得到: %q", string(original), string(decrypted))

	want := "pay=9990&to=alice"
	if string(decrypted) != want {
		t.Fatalf("decrypted = %q, want %q", string(decrypted), want)
	}
}

// TestHMACSHA256 验收 Step 4.2：手写 HMAC-SHA256，与 Go 标准库 crypto/hmac 逐字节对拍。
// 运行命令：go test -v ./crypto/step04_aead -run TestHMACSHA256
func TestHMACSHA256(t *testing.T) {
	cases := []struct {
		name string
		key  []byte
		msg  []byte
	}{
		{
			name: "短密钥 + 普通消息",
			key:  []byte("secret-key"),
			msg:  []byte("hello netlabs hmac"),
		},
		{
			name: "空密钥 + 空消息",
			key:  []byte{},
			msg:  []byte{},
		},
		{
			name: "刚好 64 字节密钥（SHA-256 块大小边界）",
			key:  bytes.Repeat([]byte{0xAB}, 64),
			msg:  []byte("exact block size key"),
		},
		{
			name: "超长密钥（>64 字节，必须先 SHA-256 压缩）",
			key:  bytes.Repeat([]byte("long-key-"), 15), // 135 字节
			msg:  []byte("message authenticated with >64 byte key"),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := HMACSHA256(tc.key, tc.msg)

			mac := hmac.New(sha256.New, tc.key)
			mac.Write(tc.msg)
			want := mac.Sum(nil)

			if !bytes.Equal(got, want) {
				t.Fatalf("HMACSHA256 mismatch\ngot:  %x\nwant: %x", got, want)
			}
		})
	}
}

// TestEncryptThenMAC 验收 Step 4.3：用你自己的 AES-128-CTR + HMAC-SHA256 组装 Encrypt-then-MAC，
// 彻底封杀比特翻转攻击以及对 IV / AAD / Tag 的任意篡改。
// 运行命令：go test -v ./crypto/step04_aead -run TestEncryptThenMAC
func TestEncryptThenMAC(t *testing.T) {
	encKey := []byte("enc-key-16-bytes") // 16 字节
	macKey := []byte("mac-key-32-bytes-for-hmac-sha256")
	iv := []byte("unique-iv-16byte")
	plaintext := []byte("pay=0010&to=alice")
	aad := []byte("frame_id=42;dst=bank.example.com:443")

	// 1. 正常封装与解封
	sealed, err := SealEtM(encKey, macKey, iv, plaintext, aad)
	if err != nil {
		t.Fatalf("SealEtM failed: %v", err)
	}
	if len(sealed) != len(plaintext)+sha256.Size {
		t.Fatalf("sealed len = %d, want %d (len(plaintext) + 32)", len(sealed), len(plaintext)+sha256.Size)
	}

	gotPT, err := OpenEtM(encKey, macKey, iv, sealed, aad)
	if err != nil {
		t.Fatalf("OpenEtM failed: %v", err)
	}
	if !bytes.Equal(gotPT, plaintext) {
		t.Fatalf("OpenEtM = %q, want %q", gotPT, plaintext)
	}

	// 2. 重演 Step 4.1 的比特翻转攻击：这次必须被当场拦截！
	tampered := TamperCTR(sealed, 4, []byte("0010"), []byte("9990"))
	if _, err := OpenEtM(encKey, macKey, iv, tampered, aad); !errors.Is(err, ErrAuthFailed) {
		t.Fatalf("篡改密文后 OpenEtM err = %v, want ErrAuthFailed", err)
	}
	t.Log("[防御成功] CTR 比特翻转攻击被 Encrypt-then-MAC 当场拦截！")

	// 3. 篡改 1 bit AAD（例如中间人改了帧头里的目标地址或帧序号）
	badAAD := []byte(strings.Replace(string(aad), "42", "99", 1))
	if _, err := OpenEtM(encKey, macKey, iv, sealed, badAAD); !errors.Is(err, ErrAuthFailed) {
		t.Fatalf("篡改 AAD 后 OpenEtM err = %v, want ErrAuthFailed", err)
	}

	// 4. 篡改 1 bit IV
	badIV := append([]byte(nil), iv...)
	badIV[0] ^= 0x01
	if _, err := OpenEtM(encKey, macKey, badIV, sealed, aad); !errors.Is(err, ErrAuthFailed) {
		t.Fatalf("篡改 IV 后 OpenEtM err = %v, want ErrAuthFailed", err)
	}

	// 5. 篡改 1 bit Tag
	badTag := append([]byte(nil), sealed...)
	badTag[len(badTag)-1] ^= 0x01
	if _, err := OpenEtM(encKey, macKey, iv, badTag, aad); !errors.Is(err, ErrAuthFailed) {
		t.Fatalf("篡改 Tag 后 OpenEtM err = %v, want ErrAuthFailed", err)
	}

	// 6. 截断密文（长度不足 32 字节 Tag）
	if _, err := OpenEtM(encKey, macKey, iv, sealed[:10], aad); !errors.Is(err, ErrAuthFailed) {
		t.Fatalf("截断密文后 OpenEtM err = %v, want ErrAuthFailed", err)
	}
}

// TestAESGCM 验收 Step 4.4：标准库 AES-GCM 封装实战（直通 Mini-Gateway Lab 3）。
// 运行命令：go test -v ./crypto/step04_aead -run TestAESGCM
func TestAESGCM(t *testing.T) {
	key := []byte("netstack-lab3-k!") // 16 字节 (AES-128-GCM)
	nonce := []byte("12byte-nonce")   // 12 字节标准 GCM Nonce
	plaintext := []byte("GET / HTTP/1.1\r\nHost: google.com\r\n\r\n")
	aad := []byte("stream=1;type=DATA")

	sealed, err := SealAESGCM(key, nonce, plaintext, aad)
	if err != nil {
		t.Fatalf("SealAESGCM failed: %v", err)
	}
	// AES-GCM 默认认证标签长度为 16 字节（比 HMAC-SHA256 省一半带宽）
	if len(sealed) != len(plaintext)+16 {
		t.Fatalf("AES-GCM sealed len = %d, want %d (len(plaintext) + 16)", len(sealed), len(plaintext)+16)
	}

	gotPT, err := OpenAESGCM(key, nonce, sealed, aad)
	if err != nil {
		t.Fatalf("OpenAESGCM failed: %v", err)
	}
	if !bytes.Equal(gotPT, plaintext) {
		t.Fatalf("OpenAESGCM = %q, want %q", gotPT, plaintext)
	}

	// 篡改密文任意 1 bit → 必须返回 ErrAuthFailed
	badCT := append([]byte(nil), sealed...)
	badCT[0] ^= 0x80
	if _, err := OpenAESGCM(key, nonce, badCT, aad); !errors.Is(err, ErrAuthFailed) {
		t.Fatalf("AES-GCM 篡改密文 err = %v, want ErrAuthFailed", err)
	}

	// 篡改 AAD → 必须返回 ErrAuthFailed
	if _, err := OpenAESGCM(key, nonce, sealed, []byte("stream=2;type=DATA")); !errors.Is(err, ErrAuthFailed) {
		t.Fatalf("AES-GCM 篡改 AAD err = %v, want ErrAuthFailed", err)
	}

	// 换错 Nonce → 必须返回 ErrAuthFailed
	badNonce := []byte("12byte-noncf")
	if _, err := OpenAESGCM(key, badNonce, sealed, aad); !errors.Is(err, ErrAuthFailed) {
		t.Fatalf("AES-GCM 错 Nonce err = %v, want ErrAuthFailed", err)
	}

	t.Logf("[全系列通关] AES-GCM 密文+16B Tag 共 %d 字节，你已准备好进入 Mini-Gateway Lab 3！", len(sealed))
}
