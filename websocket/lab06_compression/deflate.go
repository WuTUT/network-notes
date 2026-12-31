package lab06_compression

import (
	"bytes"
	"compress/flate"
	"io"
	"slices"

	"network-labs/websocket/lab01_framing"
)

// Compressor 实现 RFC 7692 permessage-deflate 的压缩、解压（含 Zip Bomb 防御）以及带 RSV1 标志的帧收发。
type Compressor struct {
	cfg      *CompressConfig
	w        *flate.Writer
	buf      bytes.Buffer
	fr       io.ReadCloser
	readDict []byte
	framer   *Framer
}

// NewCompressor 创建并校验压缩编解码器。
func NewCompressor(cfg CompressConfig) (*Compressor, error) {

	level := flate.DefaultCompression
	if cfg.CompressionLevel > 0 {
		level = cfg.CompressionLevel
	}
	if cfg.MaxDecompressedSize <= 0 {
		cfg.MaxDecompressedSize = DefaultMaxDecompressedSize
	}
	framer, err := NewFramer(nil, nil, lab01_framing.Config{
		Role: cfg.Role,
	})
	if err != nil {
		return nil, err
	}
	fr := flate.NewReaderDict(bytes.NewReader(nil), nil)
	c := &Compressor{
		cfg:    &cfg,
		fr:     fr,
		framer: framer,
	}
	w, err := flate.NewWriterDict(&c.buf, level, nil)
	if err != nil {
		return nil, err
	}
	c.w = w

	return c, nil
}

var tail4Vec = []byte{0x00, 0x00, 0xFF, 0xFF}
var tailWithFinal = []byte{0x00, 0x00, 0xFF, 0xFF, 0x01, 0x00, 0x00, 0xFF, 0xFF}

// Compress 按 RFC 7692 §7.2.1 对明文执行 Raw DEFLATE、Flush 并剥离末尾 4 字节 0x00 0x00 0xFF 0xFF。
func (c *Compressor) Compress(plaintext []byte) ([]byte, error) {
	c.buf.Reset()
	if c.cfg.Role == lab01_framing.RoleServer && c.cfg.Params.ServerNoContextTakeover {
		c.w.Reset(&c.buf)
	} else if c.cfg.Role == lab01_framing.RoleClient && c.cfg.Params.ClientNoContextTakeover {
		c.w.Reset(&c.buf)
	}
	_, err := c.w.Write(plaintext)
	if err != nil {
		return nil, err
	}
	err = c.w.Flush()
	if err != nil {
		return nil, err
	}

	return bytes.Clone(bytes.TrimSuffix(c.buf.Bytes(), tail4Vec)), nil
}

// Decompress 按 RFC 7692 §7.2.2 补回尾部 4 字节并解压，同时严格执行 MaxDecompressedSize 防解压炸弹。
func (c *Compressor) Decompress(compressed []byte) ([]byte, error) {
	c.fr.(flate.Resetter).Reset(io.MultiReader(bytes.NewReader(compressed), bytes.NewReader(tailWithFinal)), c.readDict)
	lr := io.LimitReader(c.fr, c.cfg.MaxDecompressedSize+1)
	plaintext, err := io.ReadAll(lr)
	if err != nil {
		return nil, ErrInvalidCompressedData
	}
	if int64(len(plaintext)) > c.cfg.MaxDecompressedSize {
		return nil, ErrDecompressedTooLarge
	}
	maxDict := 32 << 10
	bits := c.cfg.Params.ClientMaxWindowBits
	if c.cfg.Role == lab01_framing.RoleClient {
		bits = c.cfg.Params.ServerMaxWindowBits
	}
	if bits >= 8 && bits <= 15 {
		maxDict = 1 << bits
	}
	if (c.cfg.Role == lab01_framing.RoleServer && !c.cfg.Params.ClientNoContextTakeover) || (c.cfg.Role == lab01_framing.RoleClient && !c.cfg.Params.ServerNoContextTakeover) {
		c.readDict = append(c.readDict, plaintext...)
		if len(c.readDict) > maxDict {
			c.readDict = slices.Clone(c.readDict[len(c.readDict)-maxDict:])
		}
	}
	return plaintext, nil
}

// WriteCompressedMessage 将数据消息压缩后以 RSV1=true 写入底层流；若传入控制帧必须返回 ErrControlFrameCompressed。
func (c *Compressor) WriteCompressedMessage(w io.Writer, op lab01_framing.Opcode, payload []byte) error {
	if op.IsControl() {
		return ErrControlFrameCompressed
	}

	compressed, err := c.Compress(payload)
	if err != nil {
		return err
	}
	c.framer.w = w
	err = c.framer.WriteFrame(lab01_framing.Frame{
		FIN:     true,
		RSV1:    true,
		Opcode:  op,
		Payload: compressed,
	})
	return err
}

// ReadMaybeCompressedMessage 读取一帧（允许数据帧置 RSV1=true 并自动解压，控制帧置 RSV1=true 必须拒绝）。
// 返回值为 (opcode, 明文载荷, 是否经过压缩, error)。
func (c *Compressor) ReadMaybeCompressedMessage(r io.Reader) (op lab01_framing.Opcode, plain []byte, rsv1 bool, err error) {
	c.framer.r = r
	frame, err := c.framer.ReadFrame()
	if err != nil {
		return
	}
	if frame.RSV1 && frame.Opcode.IsControl() {
		err = ErrControlFrameCompressed
		return
	}
	op = frame.Opcode
	rsv1 = frame.RSV1
	if rsv1 {
		plain, err = c.Decompress(frame.Payload)
		if err != nil {
			return
		}
	} else {
		plain = frame.Payload
	}
	return
}
