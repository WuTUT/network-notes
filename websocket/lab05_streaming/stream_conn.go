package lab05_streaming

import (
	"encoding/binary"
	"errors"
	"io"
	"net"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"network-labs/websocket/lab01_framing"
	"network-labs/websocket/lab03_conn"
)

// StreamConn 提供面向流（io.Reader / io.WriteCloser）的 WebSocket 读写接口，
// 支持常数内存自动分片发送、逐片流式消费与 Fail-Fast UTF-8 校验。
type StreamConn struct {
	cfg        StreamConfig
	rwc        io.ReadWriteCloser
	framer     *lab01_framing.Framer
	frameLock  sync.Mutex
	hasWriter  atomic.Bool
	hasReader  atomic.Bool
	connClosed atomic.Bool
}

// NewStreamConn 在已升级的字节流连接上构建流式 WebSocket 会话。
func NewStreamConn(rwc io.ReadWriteCloser, cfg StreamConfig) (*StreamConn, error) {
	if rwc == nil || (cfg.Role != lab01_framing.RoleClient && cfg.Role != lab01_framing.RoleServer) {
		return nil, errors.New("lab05_streaming: invalid param")
	}
	if cfg.WriteBufSize <= 0 {
		cfg.WriteBufSize = DefaultWriteBufSize
	}
	if cfg.ReadLimit <= 0 {
		cfg.ReadLimit = DefaultReadLimit
	}
	framer, err := lab01_framing.NewFramer(rwc, rwc, lab01_framing.Config{
		Role:           cfg.Role,
		MaxPayloadSize: cfg.ReadLimit,
	})
	if err != nil {
		return nil, err
	}
	return &StreamConn{
		cfg:    cfg,
		rwc:    rwc,
		framer: framer,
	}, nil
}

// Close 发起优雅关闭并释放底层连接（幂等、线程安全）。
func (c *StreamConn) Close(code lab03_conn.CloseCode, reason string) error {
	if !c.connClosed.CompareAndSwap(false, true) {
		return nil
	}
	if !lab03_conn.IsValidWireCloseCode(code) {
		code = lab03_conn.CloseNormalClosure
	}
	var err error
	if c.frameLock.TryLock() {
		if netconn, ok := c.rwc.(net.Conn); ok {
			_ = netconn.SetWriteDeadline(time.Now().Add(50 * time.Millisecond))
		}
		err = c.framer.WriteFrame(lab01_framing.Frame{
			FIN:     true,
			Opcode:  lab01_framing.OpClose,
			Payload: lab03_conn.FormatClosePayload(code, reason),
		})
		c.frameLock.Unlock()
	}
	_ = c.rwc.Close()
	return err
}

func (c *StreamConn) safeWriteFrame(fin bool, op lab01_framing.Opcode, payload []byte) error {
	if c.connClosed.Load() {
		return ErrConnClosed
	}
	c.frameLock.Lock()
	defer c.frameLock.Unlock()
	if c.connClosed.Load() {
		return ErrConnClosed
	}
	return c.framer.WriteFrame(lab01_framing.Frame{
		FIN:     fin,
		Opcode:  op,
		Payload: payload,
	})
}

func (c *StreamConn) nextDataFrame() (lab01_framing.Frame, error) {
	for {
		frame, err := c.framer.ReadFrame()
		if err != nil {
			if errors.Is(err, lab01_framing.ErrFrameTooLarge) {
				_ = c.Close(lab03_conn.CloseMessageTooBig, "")
				return lab01_framing.Frame{}, ErrMessageTooBig
			}
			if isFramingProtocolError(err) {
				_ = c.Close(lab03_conn.CloseProtocolError, "")
				return lab01_framing.Frame{}, ErrProtocol
			}
			return lab01_framing.Frame{}, err
		}
		if frame.Opcode.IsControl() {
			if err := c.handleControlFrame(&frame); err != nil {
				return lab01_framing.Frame{}, err
			}
			continue
		}
		return frame, nil
	}
}

func (c *StreamConn) handleControlFrame(frame *lab01_framing.Frame) error {
	switch frame.Opcode {
	case lab01_framing.OpClose:
		return c.handleCloseFrame(frame.Payload)
	case lab01_framing.OpPing:
		if c.cfg.OnPing != nil {
			return c.cfg.OnPing(frame.Payload)
		}
		return c.safeWriteFrame(true, lab01_framing.OpPong, frame.Payload)
	case lab01_framing.OpPong:
		if c.cfg.OnPong != nil {
			c.cfg.OnPong(frame.Payload)
		}
		return nil
	default:
		_ = c.Close(lab03_conn.CloseProtocolError, "")
		return ErrProtocol
	}
}

func (c *StreamConn) handleCloseFrame(payload []byte) error {
	if len(payload) == 0 {
		_ = c.Close(lab03_conn.CloseNormalClosure, "")
		return &lab03_conn.CloseError{Code: lab03_conn.CloseNoStatusReceived}
	}
	if len(payload) == 1 {
		_ = c.Close(lab03_conn.CloseProtocolError, "")
		return ErrProtocol
	}

	closeCode := lab03_conn.CloseCode(binary.BigEndian.Uint16(payload[:2]))
	if !lab03_conn.IsValidWireCloseCode(closeCode) {
		_ = c.Close(lab03_conn.CloseProtocolError, "")
		return ErrProtocol
	}

	closeReason := payload[2:]
	if !utf8.Valid(closeReason) {
		_ = c.Close(lab03_conn.CloseInvalidPayload, "")
		return ErrInvalidUTF8
	}

	_ = c.Close(closeCode, "")
	return &lab03_conn.CloseError{Code: closeCode, Reason: string(closeReason)}
}

func isFramingProtocolError(err error) bool {
	return errors.Is(err, lab01_framing.ErrReservedBits) ||
		errors.Is(err, lab01_framing.ErrUnknownOpcode) ||
		errors.Is(err, lab01_framing.ErrFragmentedControl) ||
		errors.Is(err, lab01_framing.ErrControlPayloadTooLarge) ||
		errors.Is(err, lab01_framing.ErrMaskViolation) ||
		errors.Is(err, lab01_framing.ErrInvalidPayloadLen)
}
