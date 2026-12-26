package step02_modes

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/des"
	"errors"
	"fmt"
	"strings"
	"testing"
)

// stdBlockAdapter 把 Go 标准库的 cipher.Block（如 crypto/aes）适配成我们的 BlockCipher，
// 用来验证你的工作模式没有把 blockSize 写死成 8 字节。
type stdBlockAdapter struct {
	b cipher.Block
}

func (s stdBlockAdapter) BlockSize() int             { return s.b.BlockSize() }
func (s stdBlockAdapter) EncryptBlock(dst, src []byte) { s.b.Encrypt(dst, src) }
func (s stdBlockAdapter) DecryptBlock(dst, src []byte) { s.b.Decrypt(dst, src) }

// TestPKCS7 验收 Step 2.1：PKCS#7 填充与去填充。
// 运行命令：go test -v ./crypto/step02_modes -run TestPKCS7
func TestPKCS7(t *testing.T) {
	cases := []struct {
		name      string
		in        []byte
		blockSize int
		want      []byte
	}{
		{
			name:      "5字节补3个0x03",
			in:        []byte("hello"),
			blockSize: 8,
			want:      []byte{'h', 'e', 'l', 'l', 'o', 3, 3, 3},
		},
		{
			name:      "空消息补一整块8个0x08",
			in:        []byte{},
			blockSize: 8,
			want:      []byte{8, 8, 8, 8, 8, 8, 8, 8},
		},
		{
			name:      "刚好8字节也必须额外补一整块8个0x08",
			in:        []byte("12345678"),
			blockSize: 8,
			want:      []byte{'1', '2', '3', '4', '5', '6', '7', '8', 8, 8, 8, 8, 8, 8, 8, 8},
		},
		{
			name:      "AES 16字节块：13字节补3个0x03",
			in:        []byte("netstack-test"),
			blockSize: 16,
			want:      append([]byte("netstack-test"), 3, 3, 3),
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			orig := append([]byte(nil), tc.in...)
			padded := PKCS7Pad(tc.in, tc.blockSize)
			if !bytes.Equal(tc.in, orig) {
				t.Fatalf("PKCS7Pad 修改了调用方的原始切片")
			}
			if !bytes.Equal(padded, tc.want) {
				t.Fatalf("PKCS7Pad = % x, want % x", padded, tc.want)
			}
			unpadded, err := PKCS7Unpad(padded, tc.blockSize)
			if err != nil {
				t.Fatalf("PKCS7Unpad unexpected err: %v", err)
			}
			if !bytes.Equal(unpadded, tc.in) {
				t.Fatalf("PKCS7Unpad = % x, want % x", unpadded, tc.in)
			}
		})
	}

	// 非法填充检测
	badCases := []struct {
		name      string
		in        []byte
		blockSize int
	}{
		{"空切片", []byte{}, 8},
		{"非块大小整数倍", []byte{1, 2, 3}, 8},
		{"末尾填充值为0", []byte{'a', 'b', 'c', 'd', 'e', 'f', 'g', 0}, 8},
		{"末尾填充值大于blockSize", []byte{'a', 'b', 'c', 'd', 'e', 'f', 'g', 9}, 8},
		{"末尾填充字节不一致", []byte{'a', 'b', 'c', 'd', 'e', 2, 3, 3}, 8},
	}
	for _, bc := range badCases {
		t.Run("非法/"+bc.name, func(t *testing.T) {
			_, err := PKCS7Unpad(bc.in, bc.blockSize)
			if !errors.Is(err, ErrInvalidPadding) {
				t.Fatalf("PKCS7Unpad(% x) err = %v, want ErrInvalidPadding", bc.in, err)
			}
		})
	}
}

// buildLetterHImage 构造一张 7x7 黑白像素图（大写字母 H），每个像素用 8 字节块表示。
func buildLetterHImage() []byte {
	pattern := []string{
		"#.....#",
		"#.....#",
		"#.....#",
		"#######",
		"#.....#",
		"#.....#",
		"#.....#",
	}
	black := bytes.Repeat([]byte{0xFF}, 8)
	white := bytes.Repeat([]byte{0x00}, 8)
	var raw []byte
	for _, row := range pattern {
		for _, ch := range row {
			if ch == '#' {
				raw = append(raw, black...)
			} else {
				raw = append(raw, white...)
			}
		}
	}
	return raw
}

// renderBlockPattern 把每 8 字节密文块映射为一个视觉符号（相同密文块用相同符号），方便在终端肉眼观察模式泄露。
func renderBlockPattern(ciphertext []byte, rows, cols int) (string, int) {
	palette := []byte{'#', '.', '*', '+', '@', '%', '&', '=', '-', ':'}
	seen := make(map[string]byte)
	var sb strings.Builder
	for r := 0; r < rows; r++ {
		for c := 0; c < cols; c++ {
			idx := (r*cols + c) * 8
			blk := string(ciphertext[idx : idx+8])
			ch, ok := seen[blk]
			if !ok {
				if len(seen) < len(palette) {
					ch = palette[len(seen)]
				} else {
					ch = byte('a' + (len(seen)-len(palette))%26)
				}
				seen[blk] = ch
			}
			sb.WriteByte(ch)
			sb.WriteByte(' ')
		}
		sb.WriteByte('\n')
	}
	return sb.String(), len(seen)
}

// TestECB 验收 Step 2.2：ECB 加解密 + 终端可视化“ECB 企鹅图”泄露演示。
// 运行命令：go test -v ./crypto/step02_modes -run TestECB
func TestECB(t *testing.T) {
	key := []byte{0x13, 0x34, 0x57, 0x79, 0x9B, 0xBC, 0xDF, 0xF1}
	c, err := NewDESBlockCipher(key)
	if err != nil {
		t.Fatal(err)
	}

	// 1. 多种长度消息加解密往返
	messages := []string{"", "hi", "12345678", "GET /index.html HTTP/1.1\r\nHost: example.com\r\n\r\n"}
	for _, msg := range messages {
		ct := EncryptECB(c, []byte(msg))
		pt, err := DecryptECB(c, ct)
		if err != nil {
			t.Fatalf("DecryptECB failed for %q: %v", msg, err)
		}
		if string(pt) != msg {
			t.Fatalf("DecryptECB = %q, want %q", string(pt), msg)
		}
	}

	// 2. 经典翻车现场：ECB 模式泄露图像轮廓！
	img := buildLetterHImage() // 49 个 8 字节像素块
	ct := EncryptECB(c, img)
	visual, uniqueBlocks := renderBlockPattern(ct, 7, 7)
	t.Logf("\n[ECB 加密后的 7x7 密文块分布]（共 49 个像素块，但只出现了 %d 种不同密文块！）:\n%s", uniqueBlocks, visual)
	if uniqueBlocks != 2 {
		t.Fatalf("ECB 加密双色图应只产生 2 种像素密文块，实际 = %d", uniqueBlocks)
	}
}

// TestCBC 验收 Step 2.3：CBC 加解密（与 Go 标准库对拍 + 验证消除图像轮廓泄露）。
// 运行命令：go test -v ./crypto/step02_modes -run TestCBC
func TestCBC(t *testing.T) {
	key := []byte{0x13, 0x34, 0x57, 0x79, 0x9B, 0xBC, 0xDF, 0xF1}
	iv := []byte{0x01, 0x23, 0x45, 0x67, 0x89, 0xAB, 0xCD, 0xEF}
	c, err := NewDESBlockCipher(key)
	if err != nil {
		t.Fatal(err)
	}

	// 1. 与 Go 标准库 crypto/des + cipher.NewCBCEncrypter 对拍
	stdDES, _ := des.NewCipher(key)
	messages := []string{"", "a", "12345678", "hello CBC mode in netlabs!"}
	for _, msg := range messages {
		gotCT, err := EncryptCBC(c, iv, []byte(msg))
		if err != nil {
			t.Fatalf("EncryptCBC failed: %v", err)
		}

		// 标准库对拍
		padded := PKCS7Pad([]byte(msg), 8)
		wantCT := make([]byte, len(padded))
		cipher.NewCBCEncrypter(stdDES, iv).CryptBlocks(wantCT, padded)
		if !bytes.Equal(gotCT, wantCT) {
			t.Fatalf("EncryptCBC(%q) = %x, stdlib want %x", msg, gotCT, wantCT)
		}

		gotPT, err := DecryptCBC(c, iv, gotCT)
		if err != nil {
			t.Fatalf("DecryptCBC failed: %v", err)
		}
		if string(gotPT) != msg {
			t.Fatalf("DecryptCBC = %q, want %q", string(gotPT), msg)
		}
	}

	// 2. 解耦验证：换用标准库 AES-128（16 字节块），你的 CBC 代码应无需修改直接工作！
	aesKey := []byte("0123456789ABCDEF")
	aesIV := []byte("FEDCBA9876543210")
	stdAES, _ := aes.NewCipher(aesKey)
	aesMsg := []byte("BlockCipher interface decouples cipher from mode!")
	aesCT, err := EncryptCBC(stdBlockAdapter{stdAES}, aesIV, aesMsg)
	if err != nil {
		t.Fatalf("AES EncryptCBC failed: %v", err)
	}
	aesPT, err := DecryptCBC(stdBlockAdapter{stdAES}, aesIV, aesCT)
	if err != nil || !bytes.Equal(aesPT, aesMsg) {
		t.Fatalf("AES DecryptCBC failed: pt=%q err=%v", aesPT, err)
	}

	// 3. 重跑 7x7 字母 H 点阵：CBC 彻底消灭轮廓泄露！
	img := buildLetterHImage()
	cbcCT, err := EncryptCBC(c, iv, img)
	if err != nil {
		t.Fatal(err)
	}
	visual, uniqueBlocks := renderBlockPattern(cbcCT, 7, 7)
	t.Logf("\n[CBC 加密后的 7x7 密文块分布]（49 个像素块全部不同，共 %d 种密文块，轮廓完全消失！）:\n%s", uniqueBlocks, visual)
	if uniqueBlocks != 49 {
		t.Fatalf("CBC 加密后 49 个块应互不相同，实际 = %d", uniqueBlocks)
	}

	// 4. 换一个 IV，相同明文产出完全不同的密文
	iv2 := []byte{0xFF, 0xEE, 0xDD, 0xCC, 0xBB, 0xAA, 0x99, 0x88}
	ct1, _ := EncryptCBC(c, iv, []byte("same secret message"))
	ct2, _ := EncryptCBC(c, iv2, []byte("same secret message"))
	if bytes.Equal(ct1, ct2) {
		t.Fatalf("不同 IV 加密相同明文却产出了相同密文")
	}
}

// TestCTR 验收 Step 2.4：CTR 流加密模式（与 Go 标准库 cipher.NewCTR 逐字节对拍）。
// 运行命令：go test -v ./crypto/step02_modes -run TestCTR
func TestCTR(t *testing.T) {
	key := []byte{0x13, 0x34, 0x57, 0x79, 0x9B, 0xBC, 0xDF, 0xF1}
	// 故意选末尾为 0xFE 的计数器初值，强制测试跨字节进位（0xFE -> 0xFF -> 0x00 且高位 +1）！
	iv := []byte{0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0xFE}
	ivCopy := append([]byte(nil), iv...)

	c, err := NewDESBlockCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	stdDES, _ := des.NewCipher(key)

	// 测试各种非对齐长度（CTR 无需填充，密文长度 == 明文长度）
	lengths := []int{0, 1, 7, 8, 9, 15, 16, 17, 33, 100}
	for _, n := range lengths {
		t.Run(fmt.Sprintf("DES_len_%d", n), func(t *testing.T) {
			msg := bytes.Repeat([]byte("netstack-ctr-1!"), (n/15)+1)[:n]

			gotCT, err := CryptCTR(c, iv, msg)
			if err != nil {
				t.Fatalf("CryptCTR encrypt failed: %v", err)
			}
			if !bytes.Equal(iv, ivCopy) {
				t.Fatalf("CryptCTR 原地修改了调用方的 iv 切片！")
			}
			if len(gotCT) != len(msg) {
				t.Fatalf("CTR 密文长度 = %d, 应严格等于明文长度 %d（不需要填充）", len(gotCT), len(msg))
			}

			// 与 Go 标准库 cipher.NewCTR 对拍
			wantCT := make([]byte, len(msg))
			cipher.NewCTR(stdDES, iv).XORKeyStream(wantCT, msg)
			if !bytes.Equal(gotCT, wantCT) {
				t.Fatalf("CryptCTR = %x, stdlib want %x", gotCT, wantCT)
			}

			// 再次调用同一个 CryptCTR 即可无损解密
			gotPT, err := CryptCTR(c, iv, gotCT)
			if err != nil {
				t.Fatalf("CryptCTR decrypt failed: %v", err)
			}
			if !bytes.Equal(gotPT, msg) {
				t.Fatalf("CryptCTR decrypt mismatch: got %q, want %q", gotPT, msg)
			}
		})
	}

	// 同时用标准库 AES-128（16 字节块）验证 CTR
	aesKey := []byte("0123456789ABCDEF")
	aesIV := []byte{0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0xFF, 0xFF}
	stdAES, _ := aes.NewCipher(aesKey)
	msg := []byte("AES-CTR with carry across 2 bytes works seamlessly!")
	gotCT, err := CryptCTR(stdBlockAdapter{stdAES}, aesIV, msg)
	if err != nil {
		t.Fatal(err)
	}
	wantCT := make([]byte, len(msg))
	cipher.NewCTR(stdAES, aesIV).XORKeyStream(wantCT, msg)
	if !bytes.Equal(gotCT, wantCT) {
		t.Fatalf("AES-CTR = %x, stdlib want %x", gotCT, wantCT)
	}
}

// TestCTRNonceReuse 验收 Step 2.5：亲眼见证 CTR 复用 (Key, IV) 的灾难性后果（Two-Time Pad）。
// 运行命令：go test -v ./crypto/step02_modes -run TestCTRNonceReuse
func TestCTRNonceReuse(t *testing.T) {
	key := []byte{0x13, 0x34, 0x57, 0x79, 0x9B, 0xBC, 0xDF, 0xF1}
	reusedIV := []byte{0x11, 0x22, 0x33, 0x44, 0x55, 0x66, 0x77, 0x88}
	c, _ := NewDESBlockCipher(key)

	m1 := []byte("GET /public HTTP/1.1  ") // 攻击者已知或可猜到的明文 1
	m2 := []byte("Transfer $9999 to Bob!") // 受害者的机密明文 2

	c1, err := CryptCTR(c, reusedIV, m1)
	if err != nil {
		t.Fatal(err)
	}
	c2, err := CryptCTR(c, reusedIV, m2)
	if err != nil {
		t.Fatal(err)
	}

	// 攻击者完全不知道 key！但只要拿 c1 ^ c2 ^ m1，密钥流直接相互抵消：
	recoveredM2 := make([]byte, len(m2))
	for i := range m2 {
		recoveredM2[i] = c1[i] ^ c2[i] ^ m1[i]
	}

	t.Logf("[CTR Nonce 复用攻击] 攻击者在完全不知道密钥的情况下，通过 C1 ^ C2 ^ M1 还原出 M2 = %q", string(recoveredM2))
	if !bytes.Equal(recoveredM2, m2) {
		t.Fatalf("recovered = %q, want %q", recoveredM2, m2)
	}
}
