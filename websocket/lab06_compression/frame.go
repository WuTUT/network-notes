package lab06_compression

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"network-labs/websocket/lab01_framing"
)

// Framer 负责在无边界字节流上读写符合 RFC 6455 §5 规范的 WebSocket 二进制帧。
type Framer struct {
	r        io.Reader
	w        io.Writer
	cfg      lab01_framing.Config
	writebuf []byte
}

// NewFramer 创建一个绑定到读写流与角色配置的 Framer。
func NewFramer(r io.Reader, w io.Writer, cfg lab01_framing.Config) (*Framer, error) {
	if cfg.Role != lab01_framing.RoleServer && cfg.Role != lab01_framing.RoleClient {
		return nil, lab01_framing.ErrInvalidRole
	}
	if cfg.MaxPayloadSize <= 0 {
		cfg.MaxPayloadSize = lab01_framing.DefaultMaxPayloadSize
	}
	if cfg.MaskSource == nil {
		cfg.MaskSource = rand.Reader
	}

	framer := &Framer{r: r, w: w, cfg: cfg}
	framer.writebuf = make([]byte, 6+125)
	return framer, nil
}

func readFullMidFrame(r io.Reader, buf []byte) error {
	_, err := io.ReadFull(r, buf)
	if errors.Is(err, io.EOF) {
		return io.ErrUnexpectedEOF
	}
	return err
}

// ReadFrame 从底层字节流读取、校验并解掩码一个完整的 WebSocket 帧。
func (f *Framer) ReadFrame() (lab01_framing.Frame, error) {
	frame := lab01_framing.Frame{}
	hdf := [2]byte{}
	_, err := io.ReadFull(f.r, hdf[:])
	if err != nil {
		return frame, err
	}
	frame.FIN = (hdf[0] & (1 << 7)) != 0
	frame.RSV1 = (hdf[0] & (1 << 6)) != 0
	frame.RSV2 = (hdf[0] & (1 << 5)) != 0
	frame.RSV3 = (hdf[0] & (1 << 4)) != 0
	frame.Opcode = lab01_framing.Opcode(hdf[0] & 0x0f)

	if frame.RSV2 || frame.RSV3 {
		return frame, lab01_framing.ErrReservedBits
	}
	if !frame.Opcode.IsKnown() {
		return frame, lab01_framing.ErrUnknownOpcode
	}

	isMasked := (hdf[1] & (1 << 7)) != 0
	if (isMasked && f.cfg.Role == lab01_framing.RoleClient) || (!isMasked && f.cfg.Role == lab01_framing.RoleServer) {
		return frame, lab01_framing.ErrMaskViolation
	}
	payload0 := uint8(hdf[1] & 0x7f)

	payload1 := [8]byte{}
	payloadLen := uint64(payload0)
	switch payload0 {
	case 126:
		if err := readFullMidFrame(f.r, payload1[:2]); err != nil {
			return frame, err
		}
		payloadLen = uint64(binary.BigEndian.Uint16(payload1[:2]))
		if payloadLen <= 125 {
			return frame, lab01_framing.ErrInvalidPayloadLen
		}
	case 127:
		if err := readFullMidFrame(f.r, payload1[:]); err != nil {
			return frame, err
		}
		payloadLen = uint64(binary.BigEndian.Uint64(payload1[:]))
		if payloadLen <= 0xFFFF {
			return frame, lab01_framing.ErrInvalidPayloadLen
		}
	}
	if (payloadLen & (1 << 63)) != 0 {
		return frame, lab01_framing.ErrInvalidPayloadLen
	}

	if frame.Opcode.IsControl() {
		if payloadLen > lab01_framing.MaxControlPayload {
			return frame, lab01_framing.ErrControlPayloadTooLarge
		}
		if !frame.FIN {
			return frame, lab01_framing.ErrFragmentedControl
		}
	}

	if int64(payloadLen) > f.cfg.MaxPayloadSize {
		return frame, lab01_framing.ErrFrameTooLarge
	}

	maskKey := [4]byte{}
	if isMasked {
		if err := readFullMidFrame(f.r, maskKey[:]); err != nil {
			return frame, err
		}
	}
	if payloadLen > 0 {
		payload := make([]byte, payloadLen)
		if err := readFullMidFrame(f.r, payload); err != nil {
			return frame, err
		}
		if isMasked {
			MaskBytes(maskKey, payload, payload)
		}
		frame.Payload = payload
	}

	return frame, nil
}

// WriteFrame 校验帧合法性并按当前端点角色编码写入底层字节流。
func (f *Framer) WriteFrame(frame lab01_framing.Frame) error {
	if frame.RSV2 || frame.RSV3 {
		return lab01_framing.ErrReservedBits
	}
	if !frame.Opcode.IsKnown() {
		return lab01_framing.ErrUnknownOpcode
	}

	payloadLen := len(frame.Payload)
	if int64(payloadLen) > f.cfg.MaxPayloadSize {
		return lab01_framing.ErrFrameTooLarge
	}

	maskKey := [4]byte{}
	isMasked := f.cfg.Role == lab01_framing.RoleClient
	if isMasked {
		if _, err := io.ReadFull(f.cfg.MaskSource, maskKey[:]); err != nil {
			return err
		}
	}

	if payloadLen <= 125 {
		var err error
		f.writebuf[0] = convertToMSBByte(frame.FIN) | convertToRSVByte(frame.RSV1, frame.RSV2, frame.RSV3) | byte(frame.Opcode)
		f.writebuf[1] = convertToMSBByte(isMasked) | byte(payloadLen)
		if isMasked {
			copy(f.writebuf[2:6], maskKey[:])
			MaskBytes(maskKey, f.writebuf[6:6+payloadLen], frame.Payload)
			_, err = f.w.Write(f.writebuf[:6+payloadLen])
		} else {
			copy(f.writebuf[2:2+payloadLen], frame.Payload)
			_, err = f.w.Write(f.writebuf[:2+payloadLen])
		}
		return err
	}

	lenTag := 127
	payloadByte := 8
	if payloadLen <= 0xFFFF {
		lenTag = 126
		payloadByte = 2
	}

	hdrLen := lab01_framing.HeaderSize(payloadLen, isMasked)
	var hdr [14]byte
	hdr[0] = convertToMSBByte(frame.FIN) | convertToRSVByte(frame.RSV1, frame.RSV2, frame.RSV3) | byte(frame.Opcode)
	hdr[1] = convertToMSBByte(isMasked) | byte(lenTag)
	if payloadByte == 2 {
		binary.BigEndian.PutUint16(hdr[2:4], uint16(payloadLen))
	} else {
		binary.BigEndian.PutUint64(hdr[2:10], uint64(payloadLen))
	}
	written := frame.Payload
	if isMasked {
		copy(hdr[2+payloadByte:hdrLen], maskKey[:])
		masked := make([]byte, payloadLen)
		MaskBytes(maskKey, masked, frame.Payload)
		written = masked
	}
	bufs := net.Buffers{hdr[:hdrLen], written}
	_, err := bufs.WriteTo(f.w)
	return err
}

func convertToMSBByte(msb bool) (ret byte) {
	if msb {
		ret |= 0x80
	}
	return
}

func convertToRSVByte(rsv1, rsv2, rsv3 bool) (ret byte) {
	if rsv1 {
		ret |= 0x40
	}
	if rsv2 {
		ret |= 0x20
	}
	if rsv3 {
		ret |= 0x10
	}
	return
}

// MaskBytes 使用 4 字节掩码密钥将 src 异或写入 dst（允许 dst 与 src 指向同一切片实现原地变换）。
func MaskBytes(key [4]byte, dst, src []byte) {
	for i := range src {
		dst[i] = src[i] ^ key[i%4]
	}
}
