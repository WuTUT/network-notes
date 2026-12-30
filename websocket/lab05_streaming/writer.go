package lab05_streaming

import (
	"io"
	"sync"

	"network-labs/websocket/lab01_framing"
)

type streamWriteCloser struct {
	stream         *StreamConn
	opcode         lab01_framing.Opcode
	writebuf       []byte
	writebufOffset int
	closed         bool
	closeOnce      sync.Once
}

// NextWriter 开启一条新的出站消息流；写入数据满 WriteBufSize 时自动切分为 FIN=0 分片，
// 调用 Close() 时冲刷尾片并置 FIN=1。
func (c *StreamConn) NextWriter(op lab01_framing.Opcode) (io.WriteCloser, error) {
	if op != lab01_framing.OpText && op != lab01_framing.OpBinary {
		return nil, ErrInvalidMessageType
	}
	if c.connClosed.Load() {
		return nil, ErrConnClosed
	}
	if !c.hasWriter.CompareAndSwap(false, true) {
		return nil, ErrWriterActive
	}
	if c.connClosed.Load() {
		c.hasWriter.Store(false)
		return nil, ErrConnClosed
	}

	return &streamWriteCloser{
		stream:   c,
		opcode:   op,
		writebuf: make([]byte, c.cfg.WriteBufSize),
	}, nil
}

func (sw *streamWriteCloser) Write(p []byte) (n int, err error) {
	if sw.closed {
		return 0, ErrConnClosed
	}
	if len(p) == 0 {
		return 0, nil
	}

	writeSize := len(sw.writebuf)
	wrn := copy(sw.writebuf[sw.writebufOffset:], p)
	n += wrn
	p = p[wrn:]
	sw.writebufOffset += wrn
	if sw.writebufOffset < writeSize || len(p) == 0 {
		return n, nil
	}

	if err = sw.stream.safeWriteFrame(false, sw.opcode, sw.writebuf); err != nil {
		return n, err
	}
	sw.opcode = lab01_framing.OpContinuation

	for len(p) > writeSize {
		if err = sw.stream.safeWriteFrame(false, sw.opcode, p[:writeSize]); err != nil {
			return n, err
		}
		p = p[writeSize:]
		n += writeSize
	}

	wrn = copy(sw.writebuf, p)
	n += wrn
	sw.writebufOffset = wrn
	return n, nil
}

func (sw *streamWriteCloser) Close() error {
	var err error
	sw.closeOnce.Do(func() {
		sw.closed = true
		err = sw.stream.safeWriteFrame(true, sw.opcode, sw.writebuf[:sw.writebufOffset])
		sw.writebuf = nil
		sw.stream.hasWriter.Store(false)
	})
	return err
}
