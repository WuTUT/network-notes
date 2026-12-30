package lab08_perf

import (
	"io"

	"network-labs/websocket/lab01_framing"
)

// PooledFramer 借助 sync.Pool 复用临时编码缓冲与 MaskBytesFast 字长掩码，
// 目标是在高频中小帧读写热路径上实现 0 allocs/op（零堆分配）。
type PooledFramer struct{}

// NewPooledFramer 创建高性能池化帧编解码器。
func NewPooledFramer(r io.Reader, w io.Writer, cfg lab01_framing.Config) (*PooledFramer, error) {
	return nil, ErrNotImplemented
}

// WriteFrame 使用 sync.Pool 缓冲与 MaskBytesFast 编码并单次写出完整帧（热路径目标 0 allocs/op）。
func (f *PooledFramer) WriteFrame(frame lab01_framing.Frame) error {
	return ErrNotImplemented
}

// ReadFrameInto 读取一帧并将载荷写入调用方提供的可复用缓冲 dst（若 cap(dst) >= payloadLen 则零分配复用；
// 否则按需分配新切片），返回的 Frame.Payload 指向最终有效载荷切片。
func (f *PooledFramer) ReadFrameInto(dst []byte) (lab01_framing.Frame, error) {
	return lab01_framing.Frame{}, ErrNotImplemented
}
