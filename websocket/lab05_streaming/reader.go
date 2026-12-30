package lab05_streaming

import (
	"errors"
	"io"

	"network-labs/websocket/lab01_framing"
	"network-labs/websocket/lab03_conn"
)

type streamReader struct {
	stream    *StreamConn
	validator *UTF8Validator
	readbuf   []byte
	fin       bool
	readCnt   int64
	done      bool
}

// NextReader 阻塞等待下一条入站数据消息，返回消息类型与流式 io.Reader。
// 读取期间透明处理控制帧插队、强制 ReadLimit 上限，并对 OpText 执行增量 Fail-Fast UTF-8 校验。
func (c *StreamConn) NextReader() (lab01_framing.Opcode, io.Reader, error) {
	if c.connClosed.Load() {
		return 0, nil, ErrConnClosed
	}
	if !c.hasReader.CompareAndSwap(false, true) {
		return 0, nil, ErrReaderActive
	}

	succeeded := false
	defer func() {
		if !succeeded {
			c.hasReader.Store(false)
		}
	}()

	frame, err := c.nextDataFrame()
	if err != nil {
		return 0, nil, err
	}
	if frame.Opcode != lab01_framing.OpText && frame.Opcode != lab01_framing.OpBinary {
		_ = c.Close(lab03_conn.CloseProtocolError, "")
		return 0, nil, ErrProtocol
	}

	sr := &streamReader{stream: c}
	if frame.Opcode == lab01_framing.OpText {
		sr.validator = NewUTF8Validator()
	}
	if err := sr.acceptFrame(frame); err != nil {
		return 0, nil, err
	}

	succeeded = true
	return frame.Opcode, sr, nil
}

func (sr *streamReader) acceptFrame(frame lab01_framing.Frame) error {
	sr.readCnt += int64(len(frame.Payload))
	if sr.readCnt > sr.stream.cfg.ReadLimit {
		_ = sr.stream.Close(lab03_conn.CloseMessageTooBig, "")
		return ErrMessageTooBig
	}

	if sr.validator != nil {
		if !sr.validator.Feed(frame.Payload) {
			_ = sr.stream.Close(lab03_conn.CloseInvalidPayload, "")
			return ErrInvalidUTF8
		}
		if frame.FIN && !sr.validator.Valid() {
			_ = sr.stream.Close(lab03_conn.CloseInvalidPayload, "")
			return ErrInvalidUTF8
		}
	}

	sr.readbuf = frame.Payload
	sr.fin = frame.FIN
	return nil
}

func (sr *streamReader) finish() {
	if !sr.done {
		sr.done = true
		sr.readbuf = nil
		sr.stream.hasReader.Store(false)
	}
}

func (sr *streamReader) Read(p []byte) (int, error) {
	if sr.done {
		return 0, io.EOF
	}

	for len(sr.readbuf) == 0 {
		if sr.fin {
			sr.finish()
			return 0, io.EOF
		}

		frame, err := sr.stream.nextDataFrame()
		if err != nil {
			sr.finish()
			if errors.Is(err, io.EOF) {
				return 0, io.ErrUnexpectedEOF
			}
			return 0, err
		}
		if frame.Opcode != lab01_framing.OpContinuation {
			sr.finish()
			_ = sr.stream.Close(lab03_conn.CloseProtocolError, "")
			return 0, ErrProtocol
		}
		if err := sr.acceptFrame(frame); err != nil {
			sr.finish()
			return 0, err
		}
	}

	n := copy(p, sr.readbuf)
	sr.readbuf = sr.readbuf[n:]
	if len(sr.readbuf) == 0 {
		sr.readbuf = nil
		if sr.fin {
			sr.finish()
			return n, io.EOF
		}
	}
	return n, nil
}
