package lab08_perf

import (
	"bytes"
	"io"
	"sync"
	"testing"

	"network-labs/websocket/lab01_framing"
)

type constMaskSource struct{}

func (constMaskSource) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = byte(0xA5 + i)
	}
	return len(p), nil
}

// ---------- Level 1: MaskBytesFast 与逐字节基线全长度对拍 ----------

func TestMaskBytesFast_MatchesNaiveAllSizes(t *testing.T) {
	key := [4]byte{0x37, 0xfa, 0x21, 0x3d}

	// 穷举 0..129 全部对齐/尾部长度 + 大块非对齐长度
	sizes := make([]int, 0, 140)
	for i := 0; i <= 129; i++ {
		sizes = append(sizes, i)
	}
	sizes = append(sizes, 511, 512, 513, 4095, 4096, 4097, 65537)

	for _, n := range sizes {
		src := make([]byte, n)
		for i := range src {
			src[i] = byte((i*37 + 13) & 0xFF)
		}
		srcBackup := append([]byte(nil), src...)

		want := make([]byte, n)
		MaskBytesNaive(key, want, src)

		// 1. Out-of-place（且 dst 容量大于 src，确保不越界）
		dst := make([]byte, n+7)
		MaskBytesFast(key, dst, src)
		if !bytes.Equal(dst[:n], want) {
			t.Fatalf("len=%d out-of-place mismatch", n)
		}
		if !bytes.Equal(src, srcBackup) {
			t.Fatalf("len=%d MaskBytesFast mutated src", n)
		}

		// 2. In-place 往返
		inPlace := append([]byte(nil), src...)
		MaskBytesFast(key, inPlace, inPlace)
		if !bytes.Equal(inPlace, want) {
			t.Fatalf("len=%d in-place mask mismatch", n)
		}
		MaskBytesFast(key, inPlace, inPlace)
		if !bytes.Equal(inPlace, srcBackup) {
			t.Fatalf("len=%d in-place unmask mismatch", n)
		}
	}
}

// ---------- Level 3: PooledFramer 热路径 0 allocs/op 验收 + 并发 Pool 安全 ----------

func TestPooledFramer_ZeroAllocHotPathAndConcurrency(t *testing.T) {
	payload := bytes.Repeat([]byte("perf-hot-path-"), 32) // 448 bytes

	// 1. 验证往返正确性与多协程共享 sync.Pool 无数据竞争
	var wg sync.WaitGroup
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var wire bytes.Buffer
			cli, err := NewPooledFramer(nil, &wire, lab01_framing.Config{
				Role:       lab01_framing.RoleClient,
				MaskSource: constMaskSource{},
			})
			if err != nil {
				t.Errorf("NewPooledFramer client: %v", err)
				return
			}
			srv, err := NewPooledFramer(&wire, nil, lab01_framing.Config{
				Role: lab01_framing.RoleServer,
			})
			if err != nil {
				t.Errorf("NewPooledFramer server: %v", err)
				return
			}

			reusableDst := make([]byte, 0, 1024)
			for i := 0; i < 50; i++ {
				wire.Reset()
				if err := cli.WriteFrame(lab01_framing.Frame{
					FIN:     true,
					Opcode:  lab01_framing.OpBinary,
					Payload: payload,
				}); err != nil {
					t.Errorf("WriteFrame: %v", err)
					return
				}
				got, err := srv.ReadFrameInto(reusableDst)
				if err != nil {
					t.Errorf("ReadFrameInto: %v", err)
					return
				}
				if !bytes.Equal(got.Payload, payload) {
					t.Errorf("payload mismatch")
					return
				}
			}
		}()
	}
	wg.Wait()

	// 2. 严格验收热路径零堆分配（仅在非 -race 下执行 AllocsPerRun，避免 race 插桩引入额外计数）
	cli, err := NewPooledFramer(nil, io.Discard, lab01_framing.Config{
		Role:       lab01_framing.RoleClient,
		MaskSource: constMaskSource{},
	})
	if err != nil {
		t.Fatalf("NewPooledFramer: %v", err)
	}
	frame := lab01_framing.Frame{FIN: true, Opcode: lab01_framing.OpBinary, Payload: payload}

	// 预热一次使 sync.Pool 就绪
	if err := cli.WriteFrame(frame); err != nil {
		t.Fatalf("warmup WriteFrame: %v", err)
	}
	writeAllocs := testing.AllocsPerRun(500, func() {
		if err := cli.WriteFrame(frame); err != nil {
			t.Fatalf("WriteFrame: %v", err)
		}
	})
	if writeAllocs > 0 {
		t.Fatalf("PooledFramer.WriteFrame allocs/op = %.2f, want 0", writeAllocs)
	}

	// 预编好一帧线上字节，测试 ReadFrameInto 复用 dst 时 0 allocs/op
	var sampleWire bytes.Buffer
	enc, _ := NewPooledFramer(nil, &sampleWire, lab01_framing.Config{
		Role:       lab01_framing.RoleClient,
		MaskSource: constMaskSource{},
	})
	_ = enc.WriteFrame(frame)
	rawBytes := sampleWire.Bytes()

	var reader bytes.Reader
	srv, _ := NewPooledFramer(&reader, nil, lab01_framing.Config{Role: lab01_framing.RoleServer})
	dst := make([]byte, 0, 1024)

	readAllocs := testing.AllocsPerRun(500, func() {
		reader.Reset(rawBytes)
		if _, err := srv.ReadFrameInto(dst); err != nil {
			t.Fatalf("ReadFrameInto: %v", err)
		}
	})
	if readAllocs > 0 {
		t.Fatalf("PooledFramer.ReadFrameInto allocs/op = %.2f, want 0", readAllocs)
	}
}

// ---------- Level 4: A/B 性能基准测试（go test -bench=. -benchmem） ----------

func BenchmarkMaskBytes_Naive_vs_Fast(b *testing.B) {
	key := [4]byte{0x37, 0xfa, 0x21, 0x3d}
	for _, size := range []int{64, 1024, 16384, 65536} {
		src := bytes.Repeat([]byte("A"), size)
		dst := make([]byte, size)

		b.Run("Naive/"+itoaSize(size), func(b *testing.B) {
			b.SetBytes(int64(size))
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				MaskBytesNaive(key, dst, src)
			}
		})
		b.Run("Fast/"+itoaSize(size), func(b *testing.B) {
			b.SetBytes(int64(size))
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				MaskBytesFast(key, dst, src)
			}
		})
	}
}

func BenchmarkFramer_Lab1_vs_Lab8Pooled(b *testing.B) {
	payload := bytes.Repeat([]byte("benchmark-payload-"), 32) // 576B
	frame := lab01_framing.Frame{FIN: true, Opcode: lab01_framing.OpBinary, Payload: payload}

	b.Run("Lab1_Framer_Write576B", func(b *testing.B) {
		f, _ := lab01_framing.NewFramer(nil, io.Discard, lab01_framing.Config{
			Role:       lab01_framing.RoleClient,
			MaskSource: constMaskSource{},
		})
		b.ReportAllocs()
		b.SetBytes(int64(len(payload)))
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			_ = f.WriteFrame(frame)
		}
	})

	b.Run("Lab8_PooledFramer_Write576B", func(b *testing.B) {
		f, _ := NewPooledFramer(nil, io.Discard, lab01_framing.Config{
			Role:       lab01_framing.RoleClient,
			MaskSource: constMaskSource{},
		})
		b.ReportAllocs()
		b.SetBytes(int64(len(payload)))
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			_ = f.WriteFrame(frame)
		}
	})
}

func itoaSize(n int) string {
	switch n {
	case 64:
		return "64B"
	case 1024:
		return "1KB"
	case 16384:
		return "16KB"
	case 65536:
		return "64KB"
	default:
		return "custom"
	}
}
