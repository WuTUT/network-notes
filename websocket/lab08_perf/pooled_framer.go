package lab08_perf

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"io"
	"sync"

	"network-labs/websocket/lab01_framing"
)

var writeBufPool = sync.Pool{
	New: func() any {
		buf := make([]byte, 0, 4096) // 默认先准备 4KB 容量
		return &buf                  // 注意：存指针 *[]byte，不是 []byte！
	},
}

// PooledFramer 借助 sync.Pool 复用临时编码缓冲与 MaskBytesFast 字长掩码，
// 目标是在高频中小帧读写热路径上实现 0 allocs/op（零堆分配）。
type PooledFramer struct {
	r       io.Reader
	w       io.Writer
	cfg     *lab01_framing.Config
	readBuf [14]byte
}

// NewPooledFramer 创建高性能池化帧编解码器。
func NewPooledFramer(r io.Reader, w io.Writer, cfg lab01_framing.Config) (*PooledFramer, error) {
	if cfg.Role != lab01_framing.RoleServer && cfg.Role != lab01_framing.RoleClient {
		return nil, lab01_framing.ErrInvalidRole
	}
	if cfg.MaxPayloadSize <= 0 {
		cfg.MaxPayloadSize = lab01_framing.DefaultMaxPayloadSize
	}
	if cfg.MaskSource == nil {
		cfg.MaskSource = rand.Reader
	}
	framer := &PooledFramer{r: r, w: w, cfg: &cfg}
	return framer, nil
}

// WriteFrame 使用 sync.Pool 缓冲与 MaskBytesFast 编码并单次写出完整帧（热路径目标 0 allocs/op）。
func (f *PooledFramer) WriteFrame(frame lab01_framing.Frame) error {
	if frame.RSV1 || frame.RSV2 || frame.RSV3 {
		return lab01_framing.ErrReservedBits
	}
	if !frame.Opcode.IsKnown() {
		return lab01_framing.ErrUnknownOpcode
	}

	payloadLen := len(frame.Payload)
	if int64(payloadLen) > f.cfg.MaxPayloadSize {
		return lab01_framing.ErrFrameTooLarge
	}

	if frame.Opcode.IsControl() {
		if payloadLen > lab01_framing.MaxControlPayload {
			return lab01_framing.ErrControlPayloadTooLarge
		}
		if !frame.FIN {
			return lab01_framing.ErrFragmentedControl
		}
	}

	isMasked := f.cfg.Role == lab01_framing.RoleClient
	hdrLen := lab01_framing.HeaderSize(payloadLen, isMasked)
	payloadLenTag := byte(payloadLen)
	payloadByte := 0
	if payloadLen > 125 {
		if payloadLen <= 0xFFFF {
			payloadByte = 2
			payloadLenTag = 126
		} else {
			payloadByte = 8
			payloadLenTag = 127
		}
	}

	total := hdrLen + len(frame.Payload)

	bp := writeBufPool.Get().(*[]byte)
	buf := *bp

	if cap(buf) < total {
		buf = make([]byte, total)
	} else {
		buf = buf[:total]
	}
	hdr := buf[:hdrLen]
	hdr[0] = convertToMSBByte(frame.FIN) | byte(frame.Opcode)
	hdr[1] = convertToMSBByte(isMasked) | byte(payloadLenTag)
	switch payloadByte {
	case 2:
		binary.BigEndian.PutUint16(hdr[2:4], uint16(payloadLen))
	case 8:
		binary.BigEndian.PutUint64(hdr[2:10], uint64(payloadLen))
	}
	maskKey := buf[2+payloadByte : hdrLen]
	if isMasked {
		if _, err := io.ReadFull(f.cfg.MaskSource, maskKey[:]); err != nil {
			return err
		}
		MaskBytesFast([4]byte(maskKey), buf[hdrLen:], frame.Payload)
	} else {
		copy(buf[hdrLen:], frame.Payload)
	}
	_, err := f.w.Write(buf)
	if cap(buf) <= 64<<10 {
		*bp = buf[:0]
		writeBufPool.Put(bp)
	}

	return err
}

func convertToMSBByte(msb bool) (ret byte) {
	if msb {
		ret |= 0x80
	}
	return
}

// ReadFrameInto 读取一帧并将载荷写入调用方提供的可复用缓冲 dst（若 cap(dst) >= payloadLen 则零分配复用；
// 否则按需分配新切片），返回的 Frame.Payload 指向最终有效载荷切片。
func (f *PooledFramer) ReadFrameInto(dst []byte) (frame lab01_framing.Frame, err error) {
	hdf := f.readBuf[:2]
	_, err = io.ReadFull(f.r, hdf)
	if err != nil {
		return
	}

	frame.FIN = (hdf[0] & (1 << 7)) != 0
	frame.RSV1 = (hdf[0] & (1 << 6)) != 0
	frame.RSV2 = (hdf[0] & (1 << 5)) != 0
	frame.RSV3 = (hdf[0] & (1 << 4)) != 0
	frame.Opcode = lab01_framing.Opcode(hdf[0] & 0x0f)

	if frame.RSV1 || frame.RSV2 || frame.RSV3 {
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
	payloadLen := uint64(payload0)

	switch payload0 {
	case 126:
		payload1 := f.readBuf[2:4]
		if err := readFullMidFrame(f.r, payload1); err != nil {
			return frame, err
		}
		payloadLen = uint64(binary.BigEndian.Uint16(payload1))
		if payloadLen <= 125 {
			return frame, lab01_framing.ErrInvalidPayloadLen
		}
	case 127:
		payload1 := f.readBuf[2:10]
		if err := readFullMidFrame(f.r, payload1); err != nil {
			return frame, err
		}
		payloadLen = uint64(binary.BigEndian.Uint64(payload1))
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

	maskKey := f.readBuf[10:]
	if isMasked {
		if err := readFullMidFrame(f.r, maskKey); err != nil {
			return frame, err
		}
	}
	if payloadLen > 0 {
		payload := dst
		if uint64(cap(payload)) < payloadLen {
			payload = make([]byte, payloadLen)
		}
		payload = payload[:payloadLen]
		if err := readFullMidFrame(f.r, payload); err != nil {
			return frame, err
		}
		if isMasked {
			MaskBytesFast([4]byte(maskKey), payload, payload)
		}
		frame.Payload = payload
	}
	return
}

func readFullMidFrame(r io.Reader, buf []byte) error {
	_, err := io.ReadFull(r, buf)
	if errors.Is(err, io.EOF) {
		return io.ErrUnexpectedEOF
	}
	return err
}
