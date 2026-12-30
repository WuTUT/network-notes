package lab05_streaming

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"testing"
	"time"

	"network-labs/websocket/lab01_framing"
	"network-labs/websocket/lab03_conn"
)

// ---------- Level 1: 增量 UTF-8 DFA 边界与 Fail-Fast ----------

func TestUTF8Validator_FailFastAndSplitRune(t *testing.T) {
	// 1. 合法多字节（3B 汉字 + 4B Emoji）按单字节拆开喂入
	v := NewUTF8Validator()
	sample := []byte("世界🚀OK")
	for i, b := range sample {
		if !v.Feed([]byte{b}) {
			t.Fatalf("valid UTF-8 rejected at byte %d (0x%02x)", i, b)
		}
	}
	if !v.Valid() {
		t.Fatal("complete valid UTF-8 must be Valid()==true")
	}

	// 2. 截断的多字节汉字（只喂前 2 字节）：Feed 期间返回 true，但结束时 Valid() 必须为 false
	v.Reset()
	if !v.Feed([]byte{0xE4, 0xB8}) {
		t.Fatal("partial rune prefix should not fail Feed yet")
	}
	if v.Valid() {
		t.Fatal("truncated rune must have Valid()==false")
	}

	// 3. 经典非法序列必须在第一个非法字节处立即 Fail-Fast
	invalidCases := []struct {
		name  string
		bytes []byte
	}{
		{"OverlongSlash_C0AF", []byte{0xC0, 0xAF}},
		{"UTF16Surrogate_EDA080", []byte{0xED, 0xA0, 0x80}},
		{"AboveU10FFFF_F4908080", []byte{0xF4, 0x90, 0x80, 0x80}},
		{"StrayContinuation_80", []byte{0x80}},
		{"Overlong4Byte_F0808080", []byte{0xF0, 0x80, 0x80, 0x80}},
	}
	for _, tc := range invalidCases {
		t.Run(tc.name, func(t *testing.T) {
			v.Reset()
			if v.Feed(tc.bytes) {
				t.Fatalf("%s: expected Feed to return false", tc.name)
			}
			if v.Valid() {
				t.Fatalf("%s: expected Valid() == false after rejection", tc.name)
			}
		})
	}
}

// ---------- Level 2: NextWriter 按 WriteBufSize 自动切分分片 ----------

func TestStreamConn_NextWriterAutoFragments(t *testing.T) {
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()

	cli, err := NewStreamConn(c1, StreamConfig{
		Role:         lab01_framing.RoleClient,
		WriteBufSize: 64,
	})
	if err != nil {
		t.Fatalf("NewStreamConn: %v", err)
	}
	srvFramer, err := lab01_framing.NewFramer(c2, c2, lab01_framing.Config{Role: lab01_framing.RoleServer})
	if err != nil {
		t.Fatalf("NewFramer: %v", err)
	}

	payload := bytes.Repeat([]byte("A"), 200)
	writeDone := make(chan error, 1)
	go func() {
		w, err := cli.NextWriter(lab01_framing.OpBinary)
		if err != nil {
			writeDone <- err
			return
		}
		if _, err := w.Write(payload); err != nil {
			writeDone <- err
			return
		}
		writeDone <- w.Close()
	}()

	var frames []lab01_framing.Frame
	for {
		f, err := srvFramer.ReadFrame()
		if err != nil {
			t.Fatalf("ReadFrame: %v", err)
		}
		frames = append(frames, f)
		if f.FIN {
			break
		}
	}
	if err := <-writeDone; err != nil {
		t.Fatalf("NextWriter write/close: %v", err)
	}

	if len(frames) != 4 {
		t.Fatalf("got %d fragments, want 4 (64+64+64+8)", len(frames))
	}
	wantLens := []int{64, 64, 64, 8}
	wantOps := []lab01_framing.Opcode{lab01_framing.OpBinary, lab01_framing.OpContinuation, lab01_framing.OpContinuation, lab01_framing.OpContinuation}
	for i, f := range frames {
		if f.Opcode != wantOps[i] || len(f.Payload) != wantLens[i] || f.FIN != (i == 3) {
			t.Fatalf("frame[%d] = (op=%v len=%d fin=%v), want (op=%v len=%d fin=%v)",
				i, f.Opcode, len(f.Payload), f.FIN, wantOps[i], wantLens[i], i == 3)
		}
	}

	// 空消息（NextWriter 后直接 Close）应写出 1 个 FIN=1, len=0 帧
	go func() {
		w, err := cli.NextWriter(lab01_framing.OpText)
		if err == nil {
			_ = w.Close()
		}
	}()
	emptyF, err := srvFramer.ReadFrame()
	if err != nil {
		t.Fatalf("read empty frame: %v", err)
	}
	if !emptyF.FIN || emptyF.Opcode != lab01_framing.OpText || len(emptyF.Payload) != 0 {
		t.Fatalf("empty frame = %+v, want FIN=true OpText len=0", emptyF)
	}
}

func TestStreamConn_NextWriterMixedChunkOrderAndLifecycle(t *testing.T) {
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()

	const bufSize = 16
	cli, err := NewStreamConn(c1, StreamConfig{
		Role:         lab01_framing.RoleClient,
		WriteBufSize: bufSize,
	})
	if err != nil {
		t.Fatalf("NewStreamConn: %v", err)
	}
	srvFramer, err := lab01_framing.NewFramer(c2, c2, lab01_framing.Config{Role: lab01_framing.RoleServer})
	if err != nil {
		t.Fatalf("NewFramer: %v", err)
	}

	// 构造唯一递增字节序列，任何插队/错序/丢字节都会立刻暴露
	chunkLens := []int{5, 40, 11, 0, 3} // 半满 -> 远超 bufSize -> 凑满边界 -> 空写 -> 留尾
	totalLen := 0
	for _, l := range chunkLens {
		totalLen += l
	}
	want := make([]byte, totalLen)
	for i := range want {
		want[i] = byte(i)
	}

	writeDone := make(chan error, 1)
	go func() {
		w, err := cli.NextWriter(lab01_framing.OpBinary)
		if err != nil {
			writeDone <- err
			return
		}
		// 活跃 writer 未关闭前再次申请必须返回 ErrWriterActive
		if _, err := cli.NextWriter(lab01_framing.OpText); !errors.Is(err, ErrWriterActive) {
			writeDone <- errors.New("expected ErrWriterActive while previous writer is open")
			return
		}

		offset := 0
		for _, l := range chunkLens {
			n, err := w.Write(want[offset : offset+l])
			if err != nil {
				writeDone <- err
				return
			}
			if n != l {
				writeDone <- io.ErrShortWrite
				return
			}
			offset += l
		}
		if err := w.Close(); err != nil {
			writeDone <- err
			return
		}
		// Close 必须幂等：二次 Close 不应再写帧或报错
		writeDone <- w.Close()
	}()

	var got bytes.Buffer
	frameCount := 0
	for {
		f, err := srvFramer.ReadFrame()
		if err != nil {
			t.Fatalf("ReadFrame: %v", err)
		}
		if frameCount == 0 && f.Opcode != lab01_framing.OpBinary {
			t.Fatalf("first frame opcode = %v, want OpBinary", f.Opcode)
		}
		if frameCount > 0 && f.Opcode != lab01_framing.OpContinuation {
			t.Fatalf("frame[%d] opcode = %v, want OpContinuation", frameCount, f.Opcode)
		}
		if len(f.Payload) > bufSize {
			t.Fatalf("frame[%d] len=%d exceeds WriteBufSize=%d", frameCount, len(f.Payload), bufSize)
		}
		got.Write(f.Payload)
		frameCount++
		if f.FIN {
			break
		}
	}
	if err := <-writeDone; err != nil {
		t.Fatalf("mixed write/close: %v", err)
	}
	if !bytes.Equal(got.Bytes(), want) {
		t.Fatalf("reassembled payload mismatch (possible out-of-order flush):\ngot:  %x\nwant: %x", got.Bytes(), want)
	}
}

// ---------- Level 2: NextReader 流式消费 + 跨分片 UTF-8 + 中途 Ping 插队 ----------

func TestStreamConn_NextReaderInterleavedPingAndSplitUTF8(t *testing.T) {
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()

	srv, err := NewStreamConn(c2, StreamConfig{Role: lab01_framing.RoleServer})
	if err != nil {
		t.Fatalf("NewStreamConn: %v", err)
	}
	cliFramer, _ := lab01_framing.NewFramer(c1, c1, lab01_framing.Config{Role: lab01_framing.RoleClient})

	pongCh := make(chan string, 1)
	go func() {
		// "你好世界" 拆片并在中间插队 Ping
		raw := []byte("你好世界")
		_ = cliFramer.WriteFrame(lab01_framing.Frame{FIN: false, Opcode: lab01_framing.OpText, Payload: raw[:2]})
		_ = cliFramer.WriteFrame(lab01_framing.Frame{FIN: true, Opcode: lab01_framing.OpPing, Payload: []byte("stream-ping")})
		if pf, err := cliFramer.ReadFrame(); err == nil && pf.Opcode == lab01_framing.OpPong {
			pongCh <- string(pf.Payload)
		}
		_ = cliFramer.WriteFrame(lab01_framing.Frame{FIN: false, Opcode: lab01_framing.OpContinuation, Payload: raw[2:5]})
		_ = cliFramer.WriteFrame(lab01_framing.Frame{FIN: true, Opcode: lab01_framing.OpContinuation, Payload: raw[5:]})
	}()

	op, r, err := srv.NextReader()
	if err != nil {
		t.Fatalf("NextReader: %v", err)
	}
	if op != lab01_framing.OpText {
		t.Fatalf("op = %v, want OpText", op)
	}

	// 用极小 3 字节缓冲流式读取整条消息
	var out bytes.Buffer
	buf := make([]byte, 3)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			out.Write(buf[:n])
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("reader.Read: %v", err)
		}
	}
	if out.String() != "你好世界" {
		t.Fatalf("got %q, want %q", out.String(), "你好世界")
	}

	select {
	case p := <-pongCh:
		if p != "stream-ping" {
			t.Fatalf("pong = %q, want stream-ping", p)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("missing Pong for interleaved Ping")
	}
}

// ---------- Level 2: Autobahn 6.x 真正 Fail-Fast（不等 FIN=1 立刻发 1007 断链！） ----------

func TestStreamConn_FailFastUTF8WithoutWaitingForFIN(t *testing.T) {
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()

	srv, err := NewStreamConn(c2, StreamConfig{Role: lab01_framing.RoleServer})
	if err != nil {
		t.Fatalf("NewStreamConn: %v", err)
	}
	cliFramer, _ := lab01_framing.NewFramer(c1, c1, lab01_framing.Config{Role: lab01_framing.RoleClient})

	closeCodeCh := make(chan lab03_conn.CloseCode, 1)
	go func() {
		// 发送第 1 片（FIN=0），里面包含非法 UTF-8 0xFF，且故意永远不发第 2 片！
		_ = cliFramer.WriteFrame(lab01_framing.Frame{
			FIN:     false,
			Opcode:  lab01_framing.OpText,
			Payload: []byte{'o', 'k', 0xFF},
		})
		// 如果服务端是真正的 Fail-Fast，必须立刻发 Close(1007)，绝不能死等 FIN=1！
		if cf, err := cliFramer.ReadFrame(); err == nil && cf.Opcode == lab01_framing.OpClose && len(cf.Payload) >= 2 {
			closeCodeCh <- lab03_conn.CloseCode(binary.BigEndian.Uint16(cf.Payload[:2]))
		}
	}()

	done := make(chan error, 1)
	go func() {
		_, r, err := srv.NextReader()
		if err != nil {
			done <- err
			return
		}
		_, err = io.ReadAll(r)
		done <- err
	}()

	select {
	case err := <-done:
		if !errors.Is(err, ErrInvalidUTF8) {
			t.Fatalf("err = %v, want ErrInvalidUTF8", err)
		}
	case <-time.After(1 * time.Second):
		t.Fatal("server waited for FIN=1 instead of failing fast on invalid UTF-8 fragment!")
	}

	select {
	case code := <-closeCodeCh:
		if code != lab03_conn.CloseInvalidPayload {
			t.Fatalf("close code = %d, want 1007", code)
		}
	case <-time.After(1 * time.Second):
		t.Fatal("expected Close(1007) frame immediately on Fail-Fast UTF-8 violation")
	}
}

func TestStreamConn_ReadLimitAndReaderActive(t *testing.T) {
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()

	srv, err := NewStreamConn(c2, StreamConfig{
		Role:      lab01_framing.RoleServer,
		ReadLimit: 10,
	})
	if err != nil {
		t.Fatalf("NewStreamConn: %v", err)
	}
	cliFramer, _ := lab01_framing.NewFramer(c1, c1, lab01_framing.Config{Role: lab01_framing.RoleClient})

	closeCodeCh := make(chan lab03_conn.CloseCode, 1)
	go func() {
		// 第 1 片 6B（未超限），第 2 片 6B（累计 12B > ReadLimit=10）
		_ = cliFramer.WriteFrame(lab01_framing.Frame{FIN: false, Opcode: lab01_framing.OpBinary, Payload: []byte("123456")})
		_ = cliFramer.WriteFrame(lab01_framing.Frame{FIN: true, Opcode: lab01_framing.OpContinuation, Payload: []byte("789012")})
		if cf, err := cliFramer.ReadFrame(); err == nil && cf.Opcode == lab01_framing.OpClose && len(cf.Payload) >= 2 {
			closeCodeCh <- lab03_conn.CloseCode(binary.BigEndian.Uint16(cf.Payload[:2]))
		}
	}()

	_, r, err := srv.NextReader()
	if err != nil {
		t.Fatalf("NextReader: %v", err)
	}
	// 上一个 reader 未排空前再次调用 NextReader 必须返回 ErrReaderActive
	if _, _, err := srv.NextReader(); !errors.Is(err, ErrReaderActive) {
		t.Fatalf("second NextReader err = %v, want ErrReaderActive", err)
	}

	_, err = io.ReadAll(r)
	if !errors.Is(err, ErrMessageTooBig) {
		t.Fatalf("ReadAll err = %v, want ErrMessageTooBig", err)
	}

	select {
	case code := <-closeCodeCh:
		if code != lab03_conn.CloseMessageTooBig {
			t.Fatalf("close code = %d, want 1009", code)
		}
	case <-time.After(1 * time.Second):
		t.Fatal("expected Close(1009) frame when fragmented stream exceeds ReadLimit")
	}
}

// ---------- Level 3: 边界状态机与协议违规严苛测试 ----------

func TestStreamConn_EmptyMessageAndReadAfterEOF(t *testing.T) {
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()

	srv, err := NewStreamConn(c2, StreamConfig{Role: lab01_framing.RoleServer})
	if err != nil {
		t.Fatalf("NewStreamConn: %v", err)
	}
	cliFramer, _ := lab01_framing.NewFramer(c1, c1, lab01_framing.Config{Role: lab01_framing.RoleClient})

	go func() {
		// 先发一条空消息，再紧跟一条正常消息
		_ = cliFramer.WriteFrame(lab01_framing.Frame{FIN: true, Opcode: lab01_framing.OpText, Payload: nil})
		_ = cliFramer.WriteFrame(lab01_framing.Frame{FIN: true, Opcode: lab01_framing.OpText, Payload: []byte("next-msg")})
	}()

	// 1. 读空消息：必须立即返回空数据与 io.EOF，绝不能把 "next-msg" 吞进来
	_, r1, err := srv.NextReader()
	if err != nil {
		t.Fatalf("NextReader #1: %v", err)
	}
	data1, err := io.ReadAll(r1)
	if err != nil {
		t.Fatalf("ReadAll #1: %v", err)
	}
	if len(data1) != 0 {
		t.Fatalf("empty message got %q, want empty (leaked next message!)", string(data1))
	}
	// EOF 后再次 Read 必须继续返回 io.EOF，绝不能去读下一条消息
	var extra [8]byte
	if n, err := r1.Read(extra[:]); n != 0 || !errors.Is(err, io.EOF) {
		t.Fatalf("Read after EOF = (%d, %v), want (0, io.EOF)", n, err)
	}

	// 2. 紧接着读第二条消息必须完整拿到 "next-msg"
	_, r2, err := srv.NextReader()
	if err != nil {
		t.Fatalf("NextReader #2: %v", err)
	}
	data2, err := io.ReadAll(r2)
	if err != nil {
		t.Fatalf("ReadAll #2: %v", err)
	}
	if string(data2) != "next-msg" {
		t.Fatalf("msg #2 = %q, want %q", string(data2), "next-msg")
	}
}

func TestStreamConn_FragmentProtocolViolations(t *testing.T) {
	t.Run("NonContinuationDuringFragment", func(t *testing.T) {
		c1, c2 := net.Pipe()
		defer c1.Close()
		defer c2.Close()

		srv, _ := NewStreamConn(c2, StreamConfig{Role: lab01_framing.RoleServer})
		cliFramer, _ := lab01_framing.NewFramer(c1, c1, lab01_framing.Config{Role: lab01_framing.RoleClient})

		closeCodeCh := make(chan lab03_conn.CloseCode, 1)
		go func() {
			_ = cliFramer.WriteFrame(lab01_framing.Frame{FIN: false, Opcode: lab01_framing.OpText, Payload: []byte("part1")})
			// 违规：分片中途塞入新的 OpText 而非 OpContinuation
			_ = cliFramer.WriteFrame(lab01_framing.Frame{FIN: true, Opcode: lab01_framing.OpText, Payload: []byte("illegal")})
			if cf, err := cliFramer.ReadFrame(); err == nil && cf.Opcode == lab01_framing.OpClose && len(cf.Payload) >= 2 {
				closeCodeCh <- lab03_conn.CloseCode(binary.BigEndian.Uint16(cf.Payload[:2]))
			}
		}()

		_, r, err := srv.NextReader()
		if err != nil {
			t.Fatalf("NextReader: %v", err)
		}
		if _, err := io.ReadAll(r); !errors.Is(err, ErrProtocol) {
			t.Fatalf("ReadAll err = %v, want ErrProtocol", err)
		}
		select {
		case code := <-closeCodeCh:
			if code != lab03_conn.CloseProtocolError {
				t.Fatalf("close code = %d, want 1002", code)
			}
		case <-time.After(1 * time.Second):
			t.Fatal("expected Close(1002) on non-continuation frame during fragmentation")
		}
	})

	t.Run("UnexpectedContinuationAsFirstFrame", func(t *testing.T) {
		c1, c2 := net.Pipe()
		defer c1.Close()
		defer c2.Close()

		srv, _ := NewStreamConn(c2, StreamConfig{Role: lab01_framing.RoleServer})
		cliFramer, _ := lab01_framing.NewFramer(c1, c1, lab01_framing.Config{Role: lab01_framing.RoleClient})

		closeCodeCh := make(chan lab03_conn.CloseCode, 1)
		go func() {
			_ = cliFramer.WriteFrame(lab01_framing.Frame{FIN: true, Opcode: lab01_framing.OpContinuation, Payload: []byte("orphan")})
			if cf, err := cliFramer.ReadFrame(); err == nil && cf.Opcode == lab01_framing.OpClose && len(cf.Payload) >= 2 {
				closeCodeCh <- lab03_conn.CloseCode(binary.BigEndian.Uint16(cf.Payload[:2]))
			}
		}()

		if _, _, err := srv.NextReader(); !errors.Is(err, ErrProtocol) {
			t.Fatalf("NextReader err = %v, want ErrProtocol", err)
		}
		select {
		case code := <-closeCodeCh:
			if code != lab03_conn.CloseProtocolError {
				t.Fatalf("close code = %d, want 1002", code)
			}
		case <-time.After(1 * time.Second):
			t.Fatal("expected Close(1002) on orphan continuation frame")
		}
	})

	t.Run("SingleFrameTruncatedUTF8SendsClose1007", func(t *testing.T) {
		c1, c2 := net.Pipe()
		defer c1.Close()
		defer c2.Close()

		srv, _ := NewStreamConn(c2, StreamConfig{Role: lab01_framing.RoleServer})
		cliFramer, _ := lab01_framing.NewFramer(c1, c1, lab01_framing.Config{Role: lab01_framing.RoleClient})

		closeCodeCh := make(chan lab03_conn.CloseCode, 1)
		go func() {
			// 单帧 FIN=1 但只有 3 字节汉字的前 2 字节（0xE4 0xB8）
			_ = cliFramer.WriteFrame(lab01_framing.Frame{FIN: true, Opcode: lab01_framing.OpText, Payload: []byte{0xE4, 0xB8}})
			if cf, err := cliFramer.ReadFrame(); err == nil && cf.Opcode == lab01_framing.OpClose && len(cf.Payload) >= 2 {
				closeCodeCh <- lab03_conn.CloseCode(binary.BigEndian.Uint16(cf.Payload[:2]))
			}
		}()

		if _, _, err := srv.NextReader(); !errors.Is(err, ErrInvalidUTF8) {
			t.Fatalf("NextReader err = %v, want ErrInvalidUTF8", err)
		}
		select {
		case code := <-closeCodeCh:
			if code != lab03_conn.CloseInvalidPayload {
				t.Fatalf("close code = %d, want 1007", code)
			}
		case <-time.After(1 * time.Second):
			t.Fatal("expected Close(1007) on single-frame truncated UTF-8")
		}
	})
}

func TestStreamConn_WriterClosedAndConnClosedGuards(t *testing.T) {
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()

	cli, _ := NewStreamConn(c1, StreamConfig{Role: lab01_framing.RoleClient, WriteBufSize: 16})
	srvFramer, _ := lab01_framing.NewFramer(c2, c2, lab01_framing.Config{Role: lab01_framing.RoleServer})

	go func() {
		_, _ = srvFramer.ReadFrame() // 消费 Close 发出的空帧
		_, _ = srvFramer.ReadFrame() // 消费连接 Close 帧
	}()

	w, err := cli.NextWriter(lab01_framing.OpBinary)
	if err != nil {
		t.Fatalf("NextWriter: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("w.Close: %v", err)
	}

	// 1. Writer 关闭后再 Write 必须立即返回错误（绝不能死循环或 panic）
	writeAfterClose := make(chan error, 1)
	go func() {
		_, err := w.Write([]byte("after-close"))
		writeAfterClose <- err
	}()
	select {
	case err := <-writeAfterClose:
		if err == nil {
			t.Fatal("Write after Close must return an error")
		}
	case <-time.After(50000000 * time.Millisecond):
		t.Fatal("Write after Close hung (possible infinite loop on nil writebuf)")
	}

	// 2. StreamConn 关闭后再调用 NextWriter 必须立即返回 ErrConnClosed
	_ = cli.Close(lab03_conn.CloseNormalClosure, "bye")
	if _, err := cli.NextWriter(lab01_framing.OpText); !errors.Is(err, ErrConnClosed) {
		t.Fatalf("NextWriter after Conn.Close err = %v, want ErrConnClosed", err)
	}
}

func TestStreamConn_AbruptEOFAndCloseErrorPropagation(t *testing.T) {
	t.Run("MidFragmentEOFNotSwallowedAsCleanEOF", func(t *testing.T) {
		c1, c2 := net.Pipe()
		defer c2.Close()

		srv, _ := NewStreamConn(c2, StreamConfig{Role: lab01_framing.RoleServer})
		cliFramer, _ := lab01_framing.NewFramer(c1, c1, lab01_framing.Config{Role: lab01_framing.RoleClient})

		go func() {
			// 只发了 FIN=0 的首片，就直接粗暴断开底层连接
			_ = cliFramer.WriteFrame(lab01_framing.Frame{FIN: false, Opcode: lab01_framing.OpBinary, Payload: []byte("half")})
			_ = c1.Close()
		}()

		_, r, err := srv.NextReader()
		if err != nil {
			t.Fatalf("NextReader: %v", err)
		}
		// io.ReadAll 在遇到 io.EOF 时返回 err == nil；分片被腰斩绝不能返回 nil！
		if _, err := io.ReadAll(r); err == nil {
			t.Fatal("truncated fragmented message returned clean EOF (err == nil), want non-nil error")
		}
	})

	t.Run("PeerCloseFramePreservesCloseError", func(t *testing.T) {
		c1, c2 := net.Pipe()
		defer c1.Close()
		defer c2.Close()

		srv, _ := NewStreamConn(c2, StreamConfig{Role: lab01_framing.RoleServer})
		cliFramer, _ := lab01_framing.NewFramer(c1, c1, lab01_framing.Config{Role: lab01_framing.RoleClient})

		go func() {
			_ = cliFramer.WriteFrame(lab01_framing.Frame{
				FIN:     true,
				Opcode:  lab01_framing.OpClose,
				Payload: lab03_conn.FormatClosePayload(lab03_conn.CloseGoingAway, "bye"),
			})
			_, _ = cliFramer.ReadFrame() // 读取服务端回发的 Close 帧
		}()

		_, _, err := srv.NextReader()
		var ce *lab03_conn.CloseError
		if !errors.As(err, &ce) || ce.Code != lab03_conn.CloseGoingAway || ce.Reason != "bye" {
			t.Fatalf("NextReader err = %v, want *CloseError{Code:1001, Reason:\"bye\"}", err)
		}
	})
}
