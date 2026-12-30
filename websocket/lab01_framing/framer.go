package lab01_framing

import (
	"crypto/rand"
	"encoding/binary"
	"io"
	"net"
)

// Framer 负责在无边界字节流上读写符合 RFC 6455 §5 规范的 WebSocket 二进制帧。
type Framer struct {
	r        io.Reader
	w        io.Writer
	cfg      Config
	writebuf []byte
	maskbuf  []byte
}

// NewFramer 创建一个绑定到读写流与角色配置的 Framer。
func NewFramer(r io.Reader, w io.Writer, cfg Config) (*Framer, error) {
	if cfg.Role != RoleServer && cfg.Role != RoleClient {
		return nil, ErrInvalidRole
	}
	if cfg.MaxPayloadSize <= 0 {
		cfg.MaxPayloadSize = DefaultMaxPayloadSize
	}
	if cfg.MaskSource == nil {
		cfg.MaskSource = rand.Reader
	}

	framer := &Framer{r, w, cfg, nil, nil}
	if w != nil {
		framer.writebuf = make([]byte, 6+125)
	}
	if cfg.Role == RoleServer && r != nil {
		framer.maskbuf = make([]byte, cfg.MaxPayloadSize)
	} else if cfg.Role == RoleClient && w != nil {
		framer.maskbuf = make([]byte, cfg.MaxPayloadSize)
	}
	return framer, nil
}

// ReadFrame 从底层字节流读取、校验并解掩码一个完整的 WebSocket 帧。
func (f *Framer) ReadFrame() (Frame, error) {
	frame := Frame{}
	hdf := [2]byte{}
	_, err := io.ReadFull(f.r, hdf[:])
	if err != nil {
		return frame, err
	}
	frame.FIN = (hdf[0] & (1 << 7)) != 0
	frame.RSV1 = (hdf[0] & (1 << 6)) != 0
	frame.RSV2 = (hdf[0] & (1 << 5)) != 0
	frame.RSV3 = (hdf[0] & (1 << 4)) != 0
	frame.Opcode = Opcode(hdf[0] & 0x0f)

	if frame.RSV1 || frame.RSV2 || frame.RSV3 {
		return frame, ErrReservedBits
	}
	if !frame.Opcode.IsKnown() {
		return frame, ErrUnknownOpcode
	}

	isMasked := (hdf[1] & (1 << 7)) != 0
	if (isMasked && f.cfg.Role == RoleClient) || (!isMasked && f.cfg.Role == RoleServer) {
		return frame, ErrMaskViolation
	}
	payload0 := uint8(hdf[1] & 0x7f)

	payload1 := [8]byte{}
	payloadLen := uint64(payload0)
	switch payload0 {
	case 126:
		_, err := io.ReadFull(f.r, payload1[:2])
		if err != nil {
			return frame, io.ErrUnexpectedEOF
		}
		payloadLen = uint64(binary.BigEndian.Uint16(payload1[:2]))
		if payloadLen <= 125 {
			return frame, ErrInvalidPayloadLen
		}
	case 127:
		_, err := io.ReadFull(f.r, payload1[:])
		if err != nil {
			return frame, io.ErrUnexpectedEOF
		}
		payloadLen = uint64(binary.BigEndian.Uint64(payload1[:]))
		if payloadLen <= 0xFFFF {
			return frame, ErrInvalidPayloadLen
		}
	}
	if (payloadLen & (1 << 63)) != 0 {
		return frame, ErrInvalidPayloadLen
	}

	if frame.Opcode.IsControl() {
		if payloadLen > MaxControlPayload {
			return frame, ErrControlPayloadTooLarge
		}
		if !frame.FIN {
			return frame, ErrFragmentedControl
		}
	}

	if int64(payloadLen) > f.cfg.MaxPayloadSize {
		return frame, ErrFrameTooLarge
	}

	maskKey := [4]byte{}
	if isMasked {
		_, err := io.ReadFull(f.r, maskKey[:])
		if err != nil {
			return frame, io.ErrUnexpectedEOF
		}
	}
	if payloadLen > 0 {
		payload := make([]byte, payloadLen)
		_, err = io.ReadFull(f.r, payload[:])
		if err != nil {
			return frame, io.ErrUnexpectedEOF
		}
		if isMasked {
			MaskBytes(maskKey, payload, payload)
		}
		frame.Payload = payload
	}

	return frame, nil
}

// WriteFrame 校验帧合法性并按当前端点角色编码写入底层字节流。
func (f *Framer) WriteFrame(frame Frame) error {
	if frame.RSV1 || frame.RSV2 || frame.RSV3 {
		return ErrReservedBits
	}
	if !frame.Opcode.IsKnown() {
		return ErrUnknownOpcode
	}

	payloadLen := len(frame.Payload)
	if int64(payloadLen) > f.cfg.MaxPayloadSize {
		return ErrFrameTooLarge
	}

	if frame.Opcode.IsControl() {
		if payloadLen > MaxControlPayload {
			return ErrControlPayloadTooLarge
		}
		if !frame.FIN {
			return ErrFragmentedControl
		}
	}

	maskKey := [4]byte{}
	isMasked := f.cfg.Role == RoleClient
	if isMasked {
		_, err := f.cfg.MaskSource.Read(maskKey[:])
		if err != nil {
			return err
		}
	}

	if payloadLen <= 125 {
		var err error
		f.writebuf[0] = convertToMSBByte(frame.FIN) | byte(frame.Opcode)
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
	} else {
		lenTag := 127
		payloadByte := 8
		if payloadLen <= 0xFFFF {
			lenTag = 126
			payloadByte = 2
		}

		hdrLen := HeaderSize(payloadLen, isMasked)
		hdr := make([]byte, hdrLen)
		hdr[0] = convertToMSBByte(frame.FIN) | byte(frame.Opcode)
		hdr[1] = convertToMSBByte(isMasked) | byte(lenTag)
		if payloadByte == 2 {
			binary.BigEndian.PutUint16(hdr[2:2+payloadByte], uint16(payloadLen))
		} else {
			binary.BigEndian.PutUint64(hdr[2:2+payloadByte], uint64(payloadLen))
		}
		written := frame.Payload
		if isMasked {
			copy(hdr[2+payloadByte:hdrLen], maskKey[:])
			MaskBytes(maskKey, f.maskbuf[:payloadLen], frame.Payload)
			written = f.maskbuf[:payloadLen]
		}
		bufs := net.Buffers{hdr[:hdrLen], written}
		_, err := bufs.WriteTo(f.w)
		return err
	}
}

func convertToMSBByte(msb bool) (ret byte) {
	if msb {
		ret |= 0x80
	}
	return
}

// MaskBytes 使用 4 字节掩码密钥将 src 异或写入 dst（允许 dst 与 src 指向同一切片实现原地变换）。
func MaskBytes(key [4]byte, dst, src []byte) {
	for i := range dst {
		dst[i] = src[i] ^ (key[i%4])
	}
}
