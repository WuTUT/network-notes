package step03b_hash

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"math/rand"
	"testing"
)

// TestPad 验收 Step 3b.1：SHA-256 64 字节填充（含 55B / 56B / 64B 关键边界）。
// 运行命令：go test -v ./crypto/step03b_hash -run TestPad
func TestPad(t *testing.T) {
	// 1. 经典样本 "abc" (3 字节 = 24 bit = 0x18)
	orig := []byte("abc")
	padded := Pad(orig)
	if string(orig) != "abc" {
		t.Fatalf("Pad 修改了原始切片")
	}
	if len(padded) != 64 {
		t.Fatalf("len(Pad(\"abc\")) = %d, want 64", len(padded))
	}
	if !bytes.Equal(padded[:4], []byte{'a', 'b', 'c', 0x80}) {
		t.Fatalf("Pad(\"abc\")[:4] = %x, want 61626380", padded[:4])
	}
	if gotBits := binary.BigEndian.Uint64(padded[56:64]); gotBits != 24 {
		t.Fatalf("Pad(\"abc\") length field = %d, want 24", gotBits)
	}

	// 2. 边界长度测试：
	//   - 0 字节  -> 64 字节
	//   - 55 字节 -> 55 + 1(0x80) + 8(len) = 64 字节（刚好塞进 1 块）
	//   - 56 字节 -> 56 + 1(0x80) = 57 > 56，必须扩到第 2 块 = 128 字节！
	//   - 64 字节 -> 128 字节
	cases := []struct {
		inLen   int
		wantLen int
	}{
		{0, 64},
		{55, 64},
		{56, 128},
		{63, 128},
		{64, 128},
		{119, 128},
		{120, 192},
	}
	for _, tc := range cases {
		in := bytes.Repeat([]byte{'x'}, tc.inLen)
		out := Pad(in)
		if len(out) != tc.wantLen {
			t.Fatalf("len(Pad(%d bytes)) = %d, want %d", tc.inLen, len(out), tc.wantLen)
		}
		if out[tc.inLen] != 0x80 {
			t.Fatalf("Pad(%d bytes)[%d] = 0x%02x, want 0x80", tc.inLen, tc.inLen, out[tc.inLen])
		}
		if gotBits := binary.BigEndian.Uint64(out[len(out)-8:]); gotBits != uint64(tc.inLen)*8 {
			t.Fatalf("Pad(%d bytes) length field = %d, want %d", tc.inLen, gotBits, uint64(tc.inLen)*8)
		}
	}
}

// TestExpandBlock 验收 Step 3b.2：消息扩展（16 字 -> 64 字）。
// 运行命令：go test -v ./crypto/step03b_hash -run TestExpandBlock
func TestExpandBlock(t *testing.T) {
	var blk [64]byte
	copy(blk[:], []byte{'a', 'b', 'c', 0x80})
	binary.BigEndian.PutUint64(blk[56:64], 24)

	w := ExpandBlock(blk)
	if w[0] != 0x61626380 {
		t.Fatalf("W[0] = 0x%08x, want 0x61626380", w[0])
	}
	if w[15] != 0x00000018 {
		t.Fatalf("W[15] = 0x%08x, want 0x00000018", w[15])
	}
	if w[16] != 0x61626380 {
		t.Fatalf("W[16] = 0x%08x, want 0x61626380", w[16])
	}
	if w[17] != 0x000f0000 {
		t.Fatalf("W[17] = 0x%08x, want 0x000f0000", w[17])
	}
	if w[63] != 0x12b1edeb {
		t.Fatalf("W[63] = 0x%08x, want 0x12b1edeb", w[63])
	}
}

// TestCompress 验收 Step 3b.3：单块 64 轮压缩 + Davies-Meyer 前馈加法。
// 运行命令：go test -v ./crypto/step03b_hash -run TestCompress
func TestCompress(t *testing.T) {
	var blk [64]byte
	copy(blk[:], []byte{'a', 'b', 'c', 0x80})
	binary.BigEndian.PutUint64(blk[56:64], 24)

	state := initH
	Compress(&state, blk)

	want := [8]uint32{
		0xba7816bf, 0x8f01cfea, 0x414140de, 0x5dae2223,
		0xb00361a3, 0x96177a9c, 0xb410ff61, 0xf20015ad,
	}
	if state != want {
		t.Fatalf("Compress(\"abc\")\ngot:  %08x\nwant: %08x", state, want)
	}
}

// TestSum256 验收 Step 3b.4：完整 SHA-256（与 Go 标准库 crypto/sha256 对拍）。
// 运行命令：go test -v ./crypto/step03b_hash -run TestSum256
func TestSum256(t *testing.T) {
	fixed := []string{
		"",
		"abc",
		"abcdbcdecdefdefgefghfghighijhijkijkljklmklmnlmnomnopnopq", // 56 字节边界（跨 2 块）
		"netlabs hand-written SHA-256 matches Go crypto/sha256!",
	}
	for _, s := range fixed {
		got := Sum256([]byte(s))
		want := sha256.Sum256([]byte(s))
		if got != want {
			t.Fatalf("Sum256(%q)\ngot:  %x\nwant: %x", s, got, want)
		}
	}

	// 随机 100 组各种长度（0 ~ 500 字节）与标准库对拍
	rng := rand.New(rand.NewSource(256))
	for i := 0; i < 100; i++ {
		buf := make([]byte, rng.Intn(500))
		rng.Read(buf)
		got := Sum256(buf)
		want := sha256.Sum256(buf)
		if got != want {
			t.Fatalf("[case %d len=%d] Sum256 mismatch\ngot:  %x\nwant: %x", i, len(buf), got, want)
		}
	}
}

// TestLengthExtensionAttack 验收 Step 3b.5：亲手复现 SHA-256 长度扩展攻击！
// 在完全不知道服务端 secretKey 的情况下，伪造出 SHA256(secretKey || origMsg || forgedSuffix) 的合法签名！
// 运行命令：go test -v ./crypto/step03b_hash -run TestLengthExtensionAttack
func TestLengthExtensionAttack(t *testing.T) {
	// 服务端秘密（攻击者完全不知道 secretKey 的内容，只知道它长 16 字节）
	secretKey := []byte("super-secret-16b")
	origMsg := []byte("user=bob&role=guest")
	appendData := []byte("&role=admin")

	// 1. 服务端原本用错误的前缀拼接法签发了原请求的 Tag（使用标准库 crypto/sha256）
	origTag := sha256.Sum256(append(append([]byte(nil), secretKey...), origMsg...))

	// 2. 攻击者只拿到 origTag、总长度 (16 + len(origMsg)) 和想追加的 "&role=admin"，发动攻击！
	forgedSuffix, forgedTag := LengthExtensionAttack(origTag, len(secretKey)+len(origMsg), appendData)

	// 3. 攻击者把 forgedMsg = origMsg || forgedSuffix 和 forgedTag 发给服务端
	forgedMsg := append(append([]byte(nil), origMsg...), forgedSuffix...)
	if !bytes.HasSuffix(forgedMsg, appendData) {
		t.Fatalf("forgedMsg 末尾应包含恶意后缀 %q", appendData)
	}

	// 4. 服务端拿自己的 secretKey 用标准库 sha256 验签：竟然通过了！！
	serverExpectedTag := sha256.Sum256(append(append([]byte(nil), secretKey...), forgedMsg...))
	if forgedTag != serverExpectedTag {
		t.Fatalf("长度扩展攻击伪造失败\nforgedTag:         %x\nserverExpectedTag: %x", forgedTag, serverExpectedTag)
	}

	t.Logf("[长度扩展攻击成功！] 攻击者在不知道 secretKey 的情况下，伪造出合法 SHA-256 Tag = %x", forgedTag)
}
