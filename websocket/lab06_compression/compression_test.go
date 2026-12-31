package lab06_compression

import (
	"bytes"
	"crypto/rand"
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
		if !chosen.ClientNoContextTakeover {
			t.Fatalf("chosen = %+v, expected ClientNoContextTakeover=true preserved from offer", chosen)
		}
	})

	t.Run("EmptyAndUnknownOnly", func(t *testing.T) {
		for _, h := range []string{"", "   ", "x-webkit-deflate-frame", "foo; bar=1, baz"} {
			offers, err := ParseExtensionOffers(h)
			if err != nil {
				t.Fatalf("ParseExtensionOffers(%q) unexpected err: %v", h, err)
			}
			if len(offers) != 0 {
				t.Fatalf("ParseExtensionOffers(%q) got %d offers, want 0", h, len(offers))
			}
		}
	})

	t.Run("QuotedValuesWhitespaceAndCaseInsensitive", func(t *testing.T) {
		raw := `  PerMessage-Deflate ;  Server_Max_Window_Bits = "12" ;  Client_Max_Window_Bits="8" ; CLIENT_NO_CONTEXT_TAKEOVER `
		offers, err := ParseExtensionOffers(raw)
		if err != nil {
			t.Fatalf("ParseExtensionOffers: %v", err)
		}
		if len(offers) != 1 {
			t.Fatalf("len(offers) = %d, want 1", len(offers))
		}
		got := offers[0]
		if got.ServerMaxWindowBits != 12 || got.ClientMaxWindowBits != 8 || !got.ClientNoContextTakeover || got.ServerNoContextTakeover {
			t.Fatalf("got %+v, want ServerMaxWindowBits=12 ClientMaxWindowBits=8 ClientNoContextTakeover=true", got)
		}
	})

	t.Run("QuotedCommaAndSemicolonInUnknownExtension", func(t *testing.T) {
		// 引号内的逗号和分号不是分隔符，直接 strings.Split(",") / Split(";") 会在这里直接翻车
		raw := `custom-ext; tag="a,b;c", permessage-deflate; client_no_context_takeover`
		offers, err := ParseExtensionOffers(raw)
		if err != nil {
			t.Fatalf("ParseExtensionOffers(%q): %v", raw, err)
		}
		if len(offers) != 1 || !offers[0].ClientNoContextTakeover {
			t.Fatalf("got %+v, want 1 offer with ClientNoContextTakeover=true", offers)
		}
	})

	t.Run("QuotedPairEscapeInUnknownExtension", func(t *testing.T) {
		// 转义引号 \"、转义反斜杠 \\、引号内 = 以及未知扩展无值 flag
		raw := `custom-ext; flag; note="say \"a,b\""; path="C:\\"; expr="a=b=c", permessage-deflate; server_max_window_bits=11`
		offers, err := ParseExtensionOffers(raw)
		if err != nil {
			t.Fatalf("ParseExtensionOffers(%q): %v", raw, err)
		}
		if len(offers) != 1 || offers[0].ServerMaxWindowBits != 11 {
			t.Fatalf("got %+v, want 1 offer with ServerMaxWindowBits=11", offers)
		}
	})

	t.Run("FormatAndParseRoundTrip", func(t *testing.T) {
		want := DeflateParams{
			ServerNoContextTakeover: true,
			ClientNoContextTakeover: true,
			ServerMaxWindowBits:     11,
			ClientMaxWindowBits:     15,
		}
		header := FormatExtensionHeader(want)
		offers, err := ParseExtensionOffers(header)
		if err != nil {
			t.Fatalf("ParseExtensionOffers(%q): %v", header, err)
		}
		if len(offers) != 1 || offers[0] != want {
			t.Fatalf("roundtrip = %+v, want %+v (header=%q)", offers, want, header)
		}
	})

	t.Run("ValuelessClientMaxWindowBitsAllowed", func(t *testing.T) {
		offers, err := ParseExtensionOffers("permessage-deflate; client_max_window_bits")
		if err != nil {
			t.Fatalf("expected valueless client_max_window_bits to be allowed, got: %v", err)
		}
		if len(offers) != 1 || offers[0].ClientMaxWindowBits != 0 {
			t.Fatalf("got %+v, want 1 offer with ClientMaxWindowBits=0", offers)
		}
	})

	t.Run("RejectInvalidParametersAndSyntax", func(t *testing.T) {
		badHeaders := []struct {
			name   string
			header string
		}{
			{"ServerWindowTooSmall", "permessage-deflate; server_max_window_bits=7"},
			{"ClientWindowTooLarge", "permessage-deflate; client_max_window_bits=16"},
			{"NonNumericWindow", "permessage-deflate; server_max_window_bits=abc"},
			{"SignedWindow", "permessage-deflate; server_max_window_bits=+12"},
			{"NegativeWindow", "permessage-deflate; client_max_window_bits=-10"},
			{"EmptyWindowValue", "permessage-deflate; server_max_window_bits="},
			{"UnclosedQuote", `permessage-deflate; server_max_window_bits="12`},
			{"QuotedValueWithTrailingJunk", `permessage-deflate; server_max_window_bits="12"junk`},
			{"QuoteNotAtStart", `permessage-deflate; server_max_window_bits=a"12"`},
			{"ValuelessServerMaxWindowBits", "permessage-deflate; server_max_window_bits"},
			{"LeadingZeroWindowBits", "permessage-deflate; server_max_window_bits=012"},
			{"WhitespaceInsideQuotedWindowBits", `permessage-deflate; server_max_window_bits=" 12 "`},
			{"SecondOfferInvalid", "permessage-deflate, permessage-deflate; server_max_window_bits=7"},
			{"BoolParamWithValue", "permessage-deflate; server_no_context_takeover=true"},
			{"UnknownParam", "permessage-deflate; unknown_param=1"},
			{"DuplicateWindowParam", "permessage-deflate; server_max_window_bits=12; server_max_window_bits=10"},
			{"DuplicateBoolParam", "permessage-deflate; client_no_context_takeover; client_no_context_takeover"},
			{"EmptyParamSegment", "permessage-deflate; ; client_no_context_takeover"},
			{"TrailingSemicolon", "permessage-deflate; client_no_context_takeover;"},
		}
		for _, tc := range badHeaders {
			t.Run(tc.name, func(t *testing.T) {
				if _, err := ParseExtensionOffers(tc.header); !errors.Is(err, ErrInvalidExtensionHeader) {
					t.Fatalf("ParseExtensionOffers(%q) = %v, want ErrInvalidExtensionHeader", tc.header, err)
				}
			})
		}
	})

	t.Run("NegotiateEmptyOffers", func(t *testing.T) {
		if _, ok := NegotiateDeflate(nil, DeflateParams{ServerNoContextTakeover: true}); ok {
			t.Fatal("expected negotiation with nil offers to return ok=false")
		}
		if _, ok := NegotiateDeflate([]DeflateParams{}, DeflateParams{}); ok {
			t.Fatal("expected negotiation with empty offers to return ok=false")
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

// ---------- Level 3: 压缩/解压边界、输入不可变性与线格式严苛验收 ----------

func TestCompressor_EdgeCasesAndImmutability(t *testing.T) {
	comp, err := NewCompressor(CompressConfig{
		Role:                lab01_framing.RoleServer,
		MaxDecompressedSize: 64,
	})
	if err != nil {
		t.Fatalf("NewCompressor: %v", err)
	}

	t.Run("EmptyPayloadRoundTrip", func(t *testing.T) {
		for _, in := range [][]byte{nil, {}} {
			compressed, err := comp.Compress(in)
			if err != nil {
				t.Fatalf("Compress(empty): %v", err)
			}
			if bytes.HasSuffix(compressed, FlateTail[:]) {
				t.Fatal("empty compressed output must strip FlateTail")
			}
			plain, err := comp.Decompress(compressed)
			if err != nil {
				t.Fatalf("Decompress(empty): %v", err)
			}
			if len(plain) != 0 {
				t.Fatalf("Decompress(empty) len = %d, want 0", len(plain))
			}
		}
	})

	t.Run("DecompressDoesNotMutateCallerBackingArray", func(t *testing.T) {
		// 构造一个 cap > len 的切片，末尾填充哨兵字节 0xAA；
		// 若实现直接 append(compressed, FlateTail[:]...)，哨兵会被覆盖。
		rfcVector := []byte{0xf2, 0x48, 0xcd, 0xc9, 0xc9, 0x07, 0x00}
		backing := make([]byte, len(rfcVector)+8)
		copy(backing, rfcVector)
		for i := len(rfcVector); i < len(backing); i++ {
			backing[i] = 0xAA
		}
		in := backing[:len(rfcVector)]

		plain, err := comp.Decompress(in)
		if err != nil {
			t.Fatalf("Decompress: %v", err)
		}
		if string(plain) != "Hello" {
			t.Fatalf("got %q, want Hello", plain)
		}
		for i := len(rfcVector); i < len(backing); i++ {
			if backing[i] != 0xAA {
				t.Fatalf("Decompress mutated caller backing array at index %d: got 0x%02x, want 0xAA", i, backing[i])
			}
		}
	})

	t.Run("ExactMaxDecompressedSizeBoundary", func(t *testing.T) {
		exact := bytes.Repeat([]byte("X"), 64)
		exactWire, err := comp.Compress(exact)
		if err != nil {
			t.Fatalf("Compress(64B): %v", err)
		}
		got, err := comp.Decompress(exactWire)
		if err != nil {
			t.Fatalf("Decompress(exact limit 64B) should succeed, got: %v", err)
		}
		if !bytes.Equal(got, exact) {
			t.Fatal("exact limit plaintext mismatch")
		}

		over := bytes.Repeat([]byte("X"), 65)
		overWire, err := comp.Compress(over)
		if err != nil {
			t.Fatalf("Compress(65B): %v", err)
		}
		if _, err := comp.Decompress(overWire); !errors.Is(err, ErrDecompressedTooLarge) {
			t.Fatalf("Decompress(limit+1 65B) = %v, want ErrDecompressedTooLarge", err)
		}
	})

	t.Run("InvalidDeflateStreamRejected", func(t *testing.T) {
		badStreams := [][]byte{
			{0xFF, 0xFF, 0xFF, 0xFF},
			{0xf2, 0x48}, // 截断的合法流
		}
		for _, bad := range badStreams {
			if _, err := comp.Decompress(bad); !errors.Is(err, ErrInvalidCompressedData) {
				t.Fatalf("Decompress(%x) = %v, want ErrInvalidCompressedData", bad, err)
			}
		}
	})
}

func TestCompressor_FrameEdgeCasesAndConcurrency(t *testing.T) {
	cli, err := NewCompressor(CompressConfig{Role: lab01_framing.RoleClient})
	if err != nil {
		t.Fatalf("NewCompressor client: %v", err)
	}
	srv, err := NewCompressor(CompressConfig{Role: lab01_framing.RoleServer})
	if err != nil {
		t.Fatalf("NewCompressor server: %v", err)
	}

	t.Run("UncompressedFramePassthrough", func(t *testing.T) {
		var wire bytes.Buffer
		framer, err := lab01_framing.NewFramer(nil, &wire, lab01_framing.Config{Role: lab01_framing.RoleClient})
		if err != nil {
			t.Fatalf("NewFramer: %v", err)
		}
		if err := framer.WriteFrame(lab01_framing.Frame{FIN: true, Opcode: lab01_framing.OpText, Payload: []byte("plain")}); err != nil {
			t.Fatalf("WriteFrame: %v", err)
		}
		op, plain, wasCompressed, err := srv.ReadMaybeCompressedMessage(&wire)
		if err != nil {
			t.Fatalf("ReadMaybeCompressedMessage: %v", err)
		}
		if op != lab01_framing.OpText || wasCompressed || string(plain) != "plain" {
			t.Fatalf("got (op=%v compressed=%v payload=%q), want (OpText false \"plain\")", op, wasCompressed, plain)
		}
	})

	t.Run("ExtendedLength16BitCompressedFrame", func(t *testing.T) {
		// 使用随机不可压缩载荷，确保压缩后长度稳稳 > 125B，触发 16-bit 扩展长度头
		msg := make([]byte, 300)
		if _, err := rand.Read(msg); err != nil {
			t.Fatalf("rand.Read: %v", err)
		}
		var wire bytes.Buffer
		if err := cli.WriteCompressedMessage(&wire, lab01_framing.OpBinary, msg); err != nil {
			t.Fatalf("WriteCompressedMessage: %v", err)
		}
		if wire.Bytes()[1]&0x7F != 126 {
			t.Fatalf("expected 16-bit extended length marker 126, got %d", wire.Bytes()[1]&0x7F)
		}
		op, got, wasCompressed, err := srv.ReadMaybeCompressedMessage(&wire)
		if err != nil {
			t.Fatalf("ReadMaybeCompressedMessage: %v", err)
		}
		if op != lab01_framing.OpBinary || !wasCompressed || !bytes.Equal(got, msg) {
			t.Fatalf("got (op=%v compressed=%v len=%d), want (OpBinary true %d)", op, wasCompressed, len(got), len(msg))
		}
	})

	t.Run("RejectInvalidRSV23AndUnmaskedClientFrame", func(t *testing.T) {
		// RSV2=1 (0xA1), MASK=1, len=0
		rsv2 := []byte{0xA1, 0x80, 0x01, 0x02, 0x03, 0x04}
		if _, _, _, err := srv.ReadMaybeCompressedMessage(bytes.NewReader(rsv2)); err == nil {
			t.Fatal("expected error for RSV2=1 frame")
		}
		// RSV3=1 (0x91), MASK=1, len=0
		rsv3 := []byte{0x91, 0x80, 0x01, 0x02, 0x03, 0x04}
		if _, _, _, err := srv.ReadMaybeCompressedMessage(bytes.NewReader(rsv3)); err == nil {
			t.Fatal("expected error for RSV3=1 frame")
		}
		// FIN=1, RSV1=1, OpText (0xC1), MASK=0 (客户端帧未掩码违规)
		unmasked := []byte{0xC1, 0x01, 0x00}
		if _, _, _, err := srv.ReadMaybeCompressedMessage(bytes.NewReader(unmasked)); err == nil {
			t.Fatal("expected error for unmasked client frame received by server")
		}
	})

	t.Run("WriteCloseControlFrameRejected", func(t *testing.T) {
		var dummy bytes.Buffer
		if err := cli.WriteCompressedMessage(&dummy, lab01_framing.OpClose, nil); !errors.Is(err, ErrControlFrameCompressed) {
			t.Fatalf("WriteCompressedMessage(OpClose) = %v, want ErrControlFrameCompressed", err)
		}
	})
}
