package lab04_concurrency

import (
	"io"

	"network-labs/websocket/lab01_framing"
	"network-labs/websocket/lab03_conn"
)

// BinaryStream 将面向消息的 WebSocket 连接适配为标准面向字节流的 io.ReadWriteCloser，
// 使得任意上层字节流协议（如代理隧道、SSH、RPC）可以无缝承载在 WebSocket 二进制帧之上。
type BinaryStream struct {
	conn    *lab03_conn.Conn
	readbuf []byte
}

var _ io.ReadWriteCloser = (*BinaryStream)(nil)

// NewBinaryStream 基于已建立的 Lab 3 Conn 创建二进制字节流适配器。
func NewBinaryStream(conn *lab03_conn.Conn) *BinaryStream {
	return &BinaryStream{
		conn: conn,
	}
}

// Read 从 WebSocket 二进制消息流中读取字节到 p，正确处理单条消息大于 len(p) 时的跨次缓冲读取。
func (s *BinaryStream) Read(p []byte) (int, error) {
	if len(s.readbuf) == 0 {
		opcode, readbuf, err := s.conn.ReadMessage()
		s.readbuf = readbuf
		if err != nil {
			return 0, io.EOF
		}
		if opcode == lab01_framing.OpText {
			return 0, ErrUnexpectedTextMessage
		}
	}
	n := copy(p, s.readbuf)
	s.readbuf = s.readbuf[n:]
	if len(s.readbuf) == 0 {
		s.readbuf = nil // gc
	}
	return n, nil
}

// Write 将字节切片 p 作为一条 OpBinary 消息写出。
func (s *BinaryStream) Write(p []byte) (int, error) {
	n := len(p)
	if n == 0 {
		return n, nil
	}
	err := s.conn.WriteMessage(lab01_framing.OpBinary, p)
	return n, err
}

// Close 优雅关闭底层 WebSocket 会话。
func (s *BinaryStream) Close() error {
	return s.conn.Close(lab03_conn.CloseNormalClosure, "")
}
