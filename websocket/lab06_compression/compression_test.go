package lab06_compression

import (
	"bytes"
	"errors"
	"testing"

	"network-labs/websocket/lab01_framing"
)

// ---------- Level 1: RFC 7692 §7.1 扩展头解析与协商 ----------

func TestNegotiateDeflate_ParsingAndParameters(t *testing.T) {
	t.Run("ParseMultipleOffersAndIgnoreUnknown", func(t *testing.T) {
		raw := "x-webkit-deflate-frame, permessage-deflate; client_no_context_takeover; server_max_window_bits=12, permessage-deflate"
		offers, err := ParseExtensionOffers(raw)
		if err != nil {
			t.Fatalf("ParseExtensionOffers: %v", err)
		}
		if len(offers) != 2 {
			t.Fatalf("len(offers) = %d, want 2", len(offers))
		}
		if !offers[0].ClientNoContextTakeover || offers[0].ServerMaxWindowBits != 12 {
			t.Fatalf("offers[0] = %+v, want ClientNoContextTakeover=true ServerMaxWindowBits=12", offers[0])
		}

		chosen, ok := NegotiateDeflate(offers, DeflateParams{ServerNoContextTakeover: true})
		if !ok {
			t.Fatal("expected negotiation to succeed")
		}
		if !chosen.ServerNoContextTakeover {
			t.Fatalf("chosen = %+v, expected ServerNoContextTakeover=true", chosen)
		}
	})

	t.Run("RejectInvalidWindowBits", func(t *testing.T) {
		badHeaders := []string{
			"permessage-deflate; server_max_window_bits=7",
			"permessage-deflate; client_max_window_bits=16",
			"permessage-deflate; server_max_window_bits=abc",
		}
		for _, h := range badHeaders {
			if _, err := ParseExtensionOffers(h); !errors.Is(err, ErrInvalidExtensionHeader) {
				t.Fatalf("ParseExtensionOffers(%q) = %v, want ErrInvalidExtensionHeader", h, err)
			}
		}
	})
}

// ---------- Level 1: RFC 7692 §7.2.3.1 官方 "Hello" 测试向量 ----------

func TestCompressor_RFC7692HelloVector(t *testing.T) {
	comp, err := NewCompressor(CompressConfig{
		Role:   lab01_framing.RoleServer,
		Params: DeflateParams{ServerNoContextTakeover: true, ClientNoContextTakeover: true},
	})
	if err != nil {
		t.Fatalf("NewCompressor: %v", err)
	}

	// RFC 7692 §7.2.3.1 官方示例: "Hello" 的无尾标 DEFLATE 压缩字节
	rfcVector := []byte{0xf2, 0x48, 0xcd, 0xc9, 0xc9, 0x07, 0x00}
	plain, err := comp.Decompress(rfcVector)
	if err != nil {
		t.Fatalf("Decompress RFC vector: %v", err)
	}
	if string(plain) != "Hello" {
		t.Fatalf("Decompress = %q, want %q", plain, "Hello")
	}

	// 往返压缩验证：末尾绝不能残留 0x00 0x00 0xFF 0xFF
	bigJSON := bytes.Repeat([]byte(`{"symbol":"BTCUSDT","price":95000.5,"qty":1.25}`), 50)
	compressed, err := comp.Compress(bigJSON)
	if err != nil {
		t.Fatalf("Compress: %v", err)
	}
	if bytes.HasSuffix(compressed, FlateTail[:]) {
		t.Fatal("compressed output must strip RFC 7692 trailing 00 00 ff ff")
	}
	if len(compressed) >= len(bigJSON)/4 {
		t.Fatalf("expected strong compression ratio: orig=%d compressed=%d", len(bigJSON), len(compressed))
	}
	got, err := comp.Decompress(compressed)
	if err != nil {
		t.Fatalf("Decompress roundtrip: %v", err)
	}
	if !bytes.Equal(got, bigJSON) {
		t.Fatal("roundtrip plaintext mismatch")
	}
}

// ---------- Level 2: Zip Bomb（解压炸弹）安全防御 ----------

func TestCompressor_ZipBombDefense(t *testing.T) {
	attacker, err := NewCompressor(CompressConfig{
		Role:                lab01_framing.RoleClient,
		MaxDecompressedSize: 4 << 20,
	})
	if err != nil {
		t.Fatalf("NewCompressor attacker: %v", err)
	}

	// 构造 2 MiB 全零载荷 -> 压缩后仅约 2 KB（压缩比 ~1000:1！）
	bombPlain := make([]byte, 2<<20)
	bombWire, err := attacker.Compress(bombPlain)
	if err != nil {
		t.Fatalf("Compress bomb: %v", err)
	}
	t.Logf("Zip Bomb 样本: 原始=%d 字节, 压缩后仅=%d 字节", len(bombPlain), len(bombWire))

	// 服务端设置 64 KiB 解压上限，必须在爆内存前立刻拦截并返回 ErrDecompressedTooLarge
	defender, err := NewCompressor(CompressConfig{
		Role:                lab01_framing.RoleServer,
		MaxDecompressedSize: 64 << 10,
	})
	if err != nil {
		t.Fatalf("NewCompressor defender: %v", err)
	}
	_, err = defender.Decompress(bombWire)
	if !errors.Is(err, ErrDecompressedTooLarge) {
		t.Fatalf("Decompress(zip bomb) = %v, want ErrDecompressedTooLarge", err)
	}
}

// ---------- Level 2: 带 RSV1=1 的压缩帧收发 & 严禁压缩控制帧 ----------

func TestCompressor_FrameRSV1AndControlFrameRejection(t *testing.T) {
	cli, err := NewCompressor(CompressConfig{Role: lab01_framing.RoleClient})
	if err != nil {
		t.Fatalf("NewCompressor client: %v", err)
	}
	srv, err := NewCompressor(CompressConfig{Role: lab01_framing.RoleServer})
	if err != nil {
		t.Fatalf("NewCompressor server: %v", err)
	}

	// 1. 严禁对 Ping 等控制帧压缩
	var dummy bytes.Buffer
	if err := cli.WriteCompressedMessage(&dummy, lab01_framing.OpPing, []byte("hi")); !errors.Is(err, ErrControlFrameCompressed) {
		t.Fatalf("WriteCompressedMessage(OpPing) = %v, want ErrControlFrameCompressed", err)
	}

	// 2. 正常压缩文本帧（RSV1=1）客户端 -> 服务端往返
	var wire bytes.Buffer
	msg := bytes.Repeat([]byte("websocket-permessage-deflate-"), 30)
	if err := cli.WriteCompressedMessage(&wire, lab01_framing.OpText, msg); err != nil {
		t.Fatalf("WriteCompressedMessage: %v", err)
	}
	// 验证首字节 RSV1 位（0x40）确实置为 1
	if wire.Bytes()[0]&0x40 == 0 {
		t.Fatalf("expected RSV1 bit set in wire header[0]=0x%02x", wire.Bytes()[0])
	}

	op, plain, wasCompressed, err := srv.ReadMaybeCompressedMessage(&wire)
	if err != nil {
		t.Fatalf("ReadMaybeCompressedMessage: %v", err)
	}
	if op != lab01_framing.OpText || !wasCompressed || !bytes.Equal(plain, msg) {
		t.Fatalf("got (op=%v compressed=%v len=%d), want (OpText true %d)", op, wasCompressed, len(plain), len(msg))
	}

	// 3. 收到置了 RSV1=1 的恶意控制帧（FIN=1, RSV1=1, Ping=0x9 -> 0xC9, MASK=1, len=0）必须拒绝
	badCtrl := []byte{0xC9, 0x80, 0x01, 0x02, 0x03, 0x04}
	if _, _, _, err := srv.ReadMaybeCompressedMessage(bytes.NewReader(badCtrl)); !errors.Is(err, ErrControlFrameCompressed) {
		t.Fatalf("ReadMaybeCompressedMessage(compressed ping) = %v, want ErrControlFrameCompressed", err)
	}
}
