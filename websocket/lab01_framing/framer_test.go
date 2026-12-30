package lab01_framing

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"testing"
)

// oneByteReader 模拟极端 TCP 拆包：每次 Read 最多只返回 1 个字节。
type oneByteReader struct {
	data []byte
	pos  int
}

func (r *oneByteReader) Read(p []byte) (int, error) {
	if r.pos >= len(r.data) {
		return 0, io.EOF
	}
	if len(p) == 0 {
		return 0, nil
	}
	p[0] = r.data[r.pos]
	r.pos++
	return 1, nil
}

// ---------- Level 1: MaskBytes 原语与 RFC 6455 §5.7 标准向量 ----------

func TestMaskBytes_RFC57VectorAndInPlace(t *testing.T) {
	// RFC 6455 §5.7: "Hello" with masking key 0x37 0xfa 0x21 0x3d
	key := [4]byte{0x37, 0xfa, 0x21, 0x3d}
	plain := []byte("Hello")
	wantMasked := []byte{0x7f, 0x9f, 0x4d, 0x51, 0x58}

	// Out-of-place: src 不可被修改
	srcCopy := append([]byte(nil), plain...)
	dst := make([]byte, len(plain))
	MaskBytes(key, dst, srcCopy)
	if !bytes.Equal(dst, wantMasked) {
		t.Fatalf("out-of-place MaskBytes = %x, want %x", dst, wantMasked)
	}
	if !bytes.Equal(srcCopy, plain) {
		t.Fatalf("MaskBytes mutated src: got %x, want %x", srcCopy, plain)
	}

	// In-place: 再次异或应还原为原文
	MaskBytes(key, dst, dst)
	if !bytes.Equal(dst, plain) {
		t.Fatalf("in-place unmask = %q, want %q", dst, plain)
	}

	// 覆盖各种非 4 字节对齐与大长度边界（含 0 字节）
	for _, n := range []int{0, 1, 2, 3, 4, 5, 7, 8, 15, 16, 17, 1023, 1024, 1025} {
		orig := make([]byte, n)
		for i := range orig {
			orig[i] = byte(i*31 + 7)
		}
		buf := make([]byte, n)
		MaskBytes(key, buf, orig)
		MaskBytes(key, buf, buf)
		if !bytes.Equal(buf, orig) {
			t.Fatalf("roundtrip failed for length %d", n)
		}
	}
}

func TestFramer_RFC57WireVectors(t *testing.T) {
	// RFC 6455 §5.7 例 1: 服务端发送无掩码单帧文本 "Hello"
	t.Run("ServerUnmaskedHello", func(t *testing.T) {
		wantWire := []byte{0x81, 0x05, 0x48, 0x65, 0x6c, 0x6c, 0x6f}
		var buf bytes.Buffer
		srv, err := NewFramer(nil, &buf, Config{Role: RoleServer})
		if err != nil {
			t.Fatalf("NewFramer server: %v", err)
		}
		if err := srv.WriteFrame(Frame{FIN: true, Opcode: OpText, Payload: []byte("Hello")}); err != nil {
			t.Fatalf("WriteFrame: %v", err)
		}
		if !bytes.Equal(buf.Bytes(), wantWire) {
			t.Fatalf("wire = %x, want %x", buf.Bytes(), wantWire)
		}

		// 客户端读取并验证
		cli, err := NewFramer(&buf, nil, Config{Role: RoleClient})
		if err != nil {
			t.Fatalf("NewFramer client: %v", err)
		}
		got, err := cli.ReadFrame()
		if err != nil {
			t.Fatalf("ReadFrame: %v", err)
		}
		if !got.FIN || got.Opcode != OpText || string(got.Payload) != "Hello" {
			t.Fatalf("got frame %+v, want FIN=true Text 'Hello'", got)
		}
	})

	// RFC 6455 §5.7 例 2: 客户端发送掩码单帧文本 "Hello" (MaskKey = 37 fa 21 3d)
	t.Run("ClientMaskedHello", func(t *testing.T) {
		wantWire := []byte{0x81, 0x85, 0x37, 0xfa, 0x21, 0x3d, 0x7f, 0x9f, 0x4d, 0x51, 0x58}
		var buf bytes.Buffer
		maskSrc := bytes.NewReader([]byte{0x37, 0xfa, 0x21, 0x3d})
		cli, err := NewFramer(nil, &buf, Config{Role: RoleClient, MaskSource: maskSrc})
		if err != nil {
			t.Fatalf("NewFramer client: %v", err)
		}
		payload := []byte("Hello")
		if err := cli.WriteFrame(Frame{FIN: true, Opcode: OpText, Payload: payload}); err != nil {
			t.Fatalf("WriteFrame: %v", err)
		}
		// 契约关键检查：WriteFrame 绝不能原地篡改调用方传入的 payload 切片！
		if string(payload) != "Hello" {
			t.Fatalf("WriteFrame mutated caller payload: got %q, want %q", payload, "Hello")
		}
		if !bytes.Equal(buf.Bytes(), wantWire) {
			t.Fatalf("wire = %x, want %x", buf.Bytes(), wantWire)
		}

		// 服务端在极端 1 字节拆包流上读取并还原
		srv, err := NewFramer(&oneByteReader{data: buf.Bytes()}, nil, Config{Role: RoleServer})
		if err != nil {
			t.Fatalf("NewFramer server: %v", err)
		}
		got, err := srv.ReadFrame()
		if err != nil {
			t.Fatalf("ReadFrame: %v", err)
		}
		if !got.FIN || got.Opcode != OpText || string(got.Payload) != "Hello" {
			t.Fatalf("got frame %+v, want FIN=true Text 'Hello'", got)
		}
	})
}

// ---------- Level 1: 三档变长载荷边界（0, 125, 126, 65535, 65536） ----------

func TestFramer_LengthBoundariesAndRoundTrip(t *testing.T) {
	sizes := []int{0, 1, 125, 126, 127, 256, 65535, 65536, 70000}

	for _, sz := range sizes {
		payload := make([]byte, sz)
		for i := range payload {
			payload[i] = byte(i % 251)
		}

		var wire bytes.Buffer
		cli, err := NewFramer(nil, &wire, Config{Role: RoleClient, MaxPayloadSize: 1 << 20})
		if err != nil {
			t.Fatalf("NewFramer client: %v", err)
		}
		if err := cli.WriteFrame(Frame{FIN: true, Opcode: OpBinary, Payload: payload}); err != nil {
			t.Fatalf("WriteFrame(len=%d): %v", sz, err)
		}

		wantTotal := HeaderSize(sz, true) + sz
		if wire.Len() != wantTotal {
			t.Fatalf("len=%d: wire size = %d, want %d (must use minimal length encoding)", sz, wire.Len(), wantTotal)
		}

		srv, err := NewFramer(&wire, nil, Config{Role: RoleServer, MaxPayloadSize: 1 << 20})
		if err != nil {
			t.Fatalf("NewFramer server: %v", err)
		}
		got, err := srv.ReadFrame()
		if err != nil {
			t.Fatalf("ReadFrame(len=%d): %v", sz, err)
		}
		if got.Opcode != OpBinary || !got.FIN || !bytes.Equal(got.Payload, payload) {
			t.Fatalf("roundtrip mismatch for len=%d", sz)
		}
	}
}

// ---------- Level 2: RFC 6455 / Autobahn 协议合规与对抗性边界 ----------

func TestFramer_ReadAdversarialViolations(t *testing.T) {
	tests := []struct {
		name    string
		role    Role
		maxSize int64
		wire    []byte
		wantErr error
	}{
		{
			name:    "Autobahn_3.1_RSV1SetWithoutExtension",
			role:    RoleServer,
			wire:    []byte{0xC1, 0x80, 0x01, 0x02, 0x03, 0x04}, // FIN=1, RSV1=1, Text, MASK=1, len=0
			wantErr: ErrReservedBits,
		},
		{
			name:    "Autobahn_3.2_RSV2SetWithoutExtension",
			role:    RoleServer,
			wire:    []byte{0xA1, 0x80, 0x01, 0x02, 0x03, 0x04},
			wantErr: ErrReservedBits,
		},
		{
			name:    "Autobahn_3.3_RSV3SetWithoutExtension",
			role:    RoleServer,
			wire:    []byte{0x91, 0x80, 0x01, 0x02, 0x03, 0x04},
			wantErr: ErrReservedBits,
		},
		{
			name:    "Autobahn_4.1_ReservedDataOpcode0x3",
			role:    RoleServer,
			wire:    []byte{0x83, 0x80, 0x01, 0x02, 0x03, 0x04},
			wantErr: ErrUnknownOpcode,
		},
		{
			name:    "Autobahn_4.2_ReservedControlOpcode0xB",
			role:    RoleServer,
			wire:    []byte{0x8B, 0x80, 0x01, 0x02, 0x03, 0x04},
			wantErr: ErrUnknownOpcode,
		},
		{
			name:    "RFC5.1_ServerRejectsUnmaskedClientFrame",
			role:    RoleServer,
			wire:    []byte{0x81, 0x05, 'H', 'e', 'l', 'l', 'o'},
			wantErr: ErrMaskViolation,
		},
		{
			name:    "RFC5.1_ClientRejectsMaskedServerFrame",
			role:    RoleClient,
			wire:    []byte{0x81, 0x85, 0x37, 0xfa, 0x21, 0x3d, 0x7f, 0x9f, 0x4d, 0x51, 0x58},
			wantErr: ErrMaskViolation,
		},
		{
			name:    "Autobahn_2.5_FragmentedPingControlFrame",
			role:    RoleServer,
			wire:    []byte{0x09, 0x80, 0x01, 0x02, 0x03, 0x04}, // FIN=0, Ping
			wantErr: ErrFragmentedControl,
		},
		{
			name:    "Autobahn_2.4_ControlFramePayload126",
			role:    RoleServer,
			wire:    append([]byte{0x89, 0xFE, 0x00, 0x7E, 0x01, 0x02, 0x03, 0x04}, make([]byte, 126)...),
			wantErr: ErrControlPayloadTooLarge,
		},
		{
			name:    "RFC5.2_NonMinimal16BitLength",
			role:    RoleClient,
			wire:    append([]byte{0x82, 0x7E, 0x00, 0x7D}, make([]byte, 125)...), // 125 用 16-bit 编码
			wantErr: ErrInvalidPayloadLen,
		},
		{
			name:    "RFC5.2_NonMinimal64BitLength",
			role:    RoleClient,
			wire:    []byte{0x82, 0x7F, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0xFF, 0xFF}, // 65535 用 64-bit 编码
			wantErr: ErrInvalidPayloadLen,
		},
		{
			name:    "RFC5.2_64BitLengthMSBSet",
			role:    RoleClient,
			wire:    []byte{0x82, 0x7F, 0x80, 0x00, 0x00, 0x00, 0x00, 0x01, 0x00, 0x00}, // MSB=1
			wantErr: ErrInvalidPayloadLen,
		},
		{
			name:    "DoS_Huge64BitLengthRejectedBeforeAlloc",
			role:    RoleServer,
			maxSize: 1024,
			// 声明载荷为 16 GiB，但实际流里后面只有 4 字节掩码、没有任何载荷！
			// 若实现先 make([]byte, 16GiB) 会直接 OOM 崩溃；正确实现必须在分配前返回 ErrFrameTooLarge。
			wire: func() []byte {
				b := []byte{0x82, 0xFF, 0, 0, 0, 0, 0, 0, 0, 0, 0x01, 0x02, 0x03, 0x04}
				binary.BigEndian.PutUint64(b[2:10], 16<<30)
				return b
			}(),
			wantErr: ErrFrameTooLarge,
		},
		{
			name:    "TruncatedHeader_UnexpectedEOF",
			role:    RoleClient,
			wire:    []byte{0x81}, // 只给了 1 字节头
			wantErr: io.ErrUnexpectedEOF,
		},
		{
			name:    "TruncatedPayload_UnexpectedEOF",
			role:    RoleClient,
			wire:    []byte{0x81, 0x05, 'H', 'e'}, // 声明 5 字节只给 2 字节
			wantErr: io.ErrUnexpectedEOF,
		},
		{
			name:    "CleanEOFAtFrameBoundary",
			role:    RoleClient,
			wire:    nil,
			wantErr: io.EOF,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			f, err := NewFramer(bytes.NewReader(tc.wire), nil, Config{
				Role:           tc.role,
				MaxPayloadSize: tc.maxSize,
			})
			if err != nil {
				t.Fatalf("NewFramer: %v", err)
			}
			_, err = f.ReadFrame()
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("ReadFrame() error = %v, want %v", err, tc.wantErr)
			}
		})
	}
}

func TestFramer_WriteValidationAndConstructor(t *testing.T) {
	if _, err := NewFramer(nil, nil, Config{Role: 0}); !errors.Is(err, ErrInvalidRole) {
		t.Fatalf("NewFramer(invalid role) = %v, want ErrInvalidRole", err)
	}

	var buf bytes.Buffer
	f, err := NewFramer(nil, &buf, Config{Role: RoleServer})
	if err != nil {
		t.Fatalf("NewFramer: %v", err)
	}

	badFrames := []struct {
		name    string
		frame   Frame
		wantErr error
	}{
		{"RSV1Set", Frame{FIN: true, RSV1: true, Opcode: OpText}, ErrReservedBits},
		{"UnknownOpcode", Frame{FIN: true, Opcode: 0x4}, ErrUnknownOpcode},
		{"FragmentedControl", Frame{FIN: false, Opcode: OpPing}, ErrFragmentedControl},
		{"OversizedControl", Frame{FIN: true, Opcode: OpPong, Payload: make([]byte, 126)}, ErrControlPayloadTooLarge},
	}
	for _, tc := range badFrames {
		t.Run(tc.name, func(t *testing.T) {
			buf.Reset()
			err := f.WriteFrame(tc.frame)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("WriteFrame() = %v, want %v", err, tc.wantErr)
			}
			if buf.Len() != 0 {
				t.Fatalf("invalid frame wrote %d bytes to underlying writer, want 0", buf.Len())
			}
		})
	}
}
