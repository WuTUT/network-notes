package lab06_compression

import (
	"io"

	"network-labs/websocket/lab01_framing"
)

// Compressor 实现 RFC 7692 permessage-deflate 的压缩、解压（含 Zip Bomb 防御）以及带 RSV1 标志的帧收发。
type Compressor struct{}

// NewCompressor 创建并校验压缩编解码器。
func NewCompressor(cfg CompressConfig) (*Compressor, error) {
	return nil, ErrNotImplemented
}

// Compress 按 RFC 7692 §7.2.1 对明文执行 Raw DEFLATE、Flush 并剥离末尾 4 字节 0x00 0x00 0xFF 0xFF。
func (c *Compressor) Compress(plaintext []byte) ([]byte, error) {
	return nil, ErrNotImplemented
}

// Decompress 按 RFC 7692 §7.2.2 补回尾部 4 字节并解压，同时严格执行 MaxDecompressedSize 防解压炸弹。
func (c *Compressor) Decompress(compressed []byte) ([]byte, error) {
	return nil, ErrNotImplemented
}

// WriteCompressedMessage 将数据消息压缩后以 RSV1=true 写入底层流；若传入控制帧必须返回 ErrControlFrameCompressed。
func (c *Compressor) WriteCompressedMessage(w io.Writer, op lab01_framing.Opcode, payload []byte) error {
	return ErrNotImplemented
}

// ReadMaybeCompressedMessage 读取一帧（允许数据帧置 RSV1=true 并自动解压，控制帧置 RSV1=true 必须拒绝）。
// 返回值为 (opcode, 明文载荷, 是否经过压缩, error)。
func (c *Compressor) ReadMaybeCompressedMessage(r io.Reader) (lab01_framing.Opcode, []byte, bool, error) {
	return 0, nil, false, ErrNotImplemented
}
