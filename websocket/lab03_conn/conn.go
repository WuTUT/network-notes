package lab03_conn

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
)

// Conn 实现 RFC 6455 消息级会话状态机（分片重组、UTF-8 校验、控制帧插队与优雅关闭握手）。
type Conn struct {
	rwc          io.ReadWriteCloser
	cfg          ConnConfig
	framer       *lab01_framing.Framer
	frameLock    sync.Mutex
	writeMsgLock sync.Mutex
	readMsgLock  sync.Mutex
	pongMu       sync.RWMutex
	onPong       func([]byte)
	readLimit    atomic.Int64
	connClosed   atomic.Bool
}

// NewConn 在已升级的字节流连接上构建 WebSocket 会话对象。
func NewConn(rwc io.ReadWriteCloser, cfg ConnConfig) (*Conn, error) {
	if rwc == nil || (cfg.Role != lab01_framing.RoleClient && cfg.Role != lab01_framing.RoleServer) {
		return nil, errors.New("lab03_conn: conn invalid param")
	}
	if cfg.ReadLimit <= 0 {
		cfg.ReadLimit = DefaultReadLimit
	}
	if cfg.MaxFrameSize <= 0 {
		cfg.MaxFrameSize = cfg.ReadLimit
	}
	framer, err := lab01_framing.NewFramer(rwc, rwc, lab01_framing.Config{
		Role:           cfg.Role,
		MaxPayloadSize: cfg.MaxFrameSize,
	})
	if err != nil {
		return nil, err
	}
	c := &Conn{
		rwc:    rwc,
		cfg:    cfg,
		framer: framer,
		onPong: cfg.OnPong,
	}
	c.readLimit.Store(cfg.ReadLimit)
	return c, nil
}

type readState uint8

const (
	readStateIdle readState = iota + 1
	readStateTextFragment
	readStateBinaryFragment
)

func isFramingProtocolError(err error) bool {
	return errors.Is(err, lab01_framing.ErrReservedBits) ||
		errors.Is(err, lab01_framing.ErrUnknownOpcode) ||
		errors.Is(err, lab01_framing.ErrFragmentedControl) ||
		errors.Is(err, lab01_framing.ErrControlPayloadTooLarge) ||
		errors.Is(err, lab01_framing.ErrMaskViolation) ||
		errors.Is(err, lab01_framing.ErrInvalidPayloadLen)
}

func (c *Conn) handleControlMessage(frame *lab01_framing.Frame) error {
	switch frame.Opcode {
	case lab01_framing.OpClose:
		var closeError error
		if len(frame.Payload) == 0 {
			closeError = &CloseError{Code: CloseNoStatusReceived}
			_ = c.Close(CloseNormalClosure, "")
		} else if len(frame.Payload) == 1 {
			closeError = ErrProtocol
			_ = c.Close(CloseProtocolError, "close frame payload 1")
		} else {
			closeCode := CloseCode(binary.BigEndian.Uint16(frame.Payload[:2]))
			if !IsValidWireCloseCode(closeCode) {
				closeError = ErrProtocol
				_ = c.Close(CloseProtocolError, "close frame invalid wire code")
			} else {
				closeReason := frame.Payload[2:]
				if !utf8.Valid(closeReason) {
					closeError = ErrInvalidUTF8
					_ = c.Close(CloseInvalidPayload, "close frame invalid text utf8")
				} else {
					closeError = &CloseError{Code: closeCode, Reason: string(closeReason)}
					_ = c.Close(closeCode, "")
				}
			}
		}
		return closeError
	case lab01_framing.OpPing:
		if c.cfg.OnPing != nil {
			return c.cfg.OnPing(frame.Payload)
		}
		return c.Pong(frame.Payload)
	case lab01_framing.OpPong:
		c.pongMu.RLock()
		fn := c.onPong
		c.pongMu.RUnlock()
		if fn != nil {
			fn(frame.Payload)
		}
		return nil
	default:
		panic("never goto")
	}
}

func checkStateWithOpcode(state readState, code lab01_framing.Opcode) bool {
	switch state {
	case readStateIdle:
		return code == lab01_framing.OpText || code == lab01_framing.OpBinary
	case readStateTextFragment, readStateBinaryFragment:
		return code == lab01_framing.OpContinuation
	}
	return false
}

// ReadMessage 读取一条完整的文本或二进制消息，透明处理分片重组、控制帧插队与协议违规关闭。
func (c *Conn) ReadMessage() (lab01_framing.Opcode, []byte, error) {
	c.readMsgLock.Lock()
	defer c.readMsgLock.Unlock()
	state := readStateIdle

	var (
		tempPayload []byte
		resultOp    lab01_framing.Opcode
	)
readloop:
	for {
		frame, err := c.framer.ReadFrame()
		if err != nil {
			if errors.Is(err, lab01_framing.ErrFrameTooLarge) {
				_ = c.Close(CloseMessageTooBig, "frame too large")
				return 0, nil, ErrMessageTooBig
			}
			if isFramingProtocolError(err) {
				_ = c.Close(CloseProtocolError, "")
				return 0, nil, ErrProtocol
			}
			return 0, nil, err
		}
		if frame.Opcode.IsControl() {
			if err := c.handleControlMessage(&frame); err != nil {
				return 0, nil, err
			}
			continue
		}

		if !checkStateWithOpcode(state, frame.Opcode) {
			_ = c.Close(CloseProtocolError, "fragment read invalid")
			return 0, nil, ErrProtocol
		}

		limit := c.readLimit.Load()
		if state == readStateIdle {
			if int64(len(frame.Payload)) > limit {
				_ = c.Close(CloseMessageTooBig, "msg exceed limit")
				return 0, nil, ErrMessageTooBig
			}
			resultOp = frame.Opcode
			tempPayload = frame.Payload
			if frame.FIN {
				break readloop
			}
			if frame.Opcode == lab01_framing.OpText {
				state = readStateTextFragment
			} else {
				state = readStateBinaryFragment
			}
		} else {
			if int64(len(tempPayload))+int64(len(frame.Payload)) > limit {
				_ = c.Close(CloseMessageTooBig, "msg exceed limit")
				return 0, nil, ErrMessageTooBig
			}
			tempPayload = append(tempPayload, frame.Payload...)
			if frame.FIN {
				break readloop
			}
		}
	}

	if resultOp == lab01_framing.OpText && !utf8.Valid(tempPayload) {
		_ = c.Close(CloseInvalidPayload, "text invalid utf8")
		return 0, nil, ErrInvalidUTF8
	}
	return resultOp, tempPayload, nil
}

func (c *Conn) safeWriteFrame(FIN bool, op lab01_framing.Opcode, payload []byte) error {
	if c.connClosed.Load() {
		return ErrConnClosed
	}
	c.frameLock.Lock()
	defer c.frameLock.Unlock()
	if c.connClosed.Load() {
		return ErrConnClosed
	}
	return c.framer.WriteFrame(lab01_framing.Frame{
		FIN:     FIN,
		Opcode:  op,
		Payload: payload,
	})
}

// WriteMessage 将完整消息编码为单个数据帧写出。
func (c *Conn) WriteMessage(op lab01_framing.Opcode, payload []byte) error {
	if op != lab01_framing.OpText && op != lab01_framing.OpBinary {
		return ErrInvalidMessageType
	}
	c.writeMsgLock.Lock()
	defer c.writeMsgLock.Unlock()
	return c.safeWriteFrame(true, op, payload)
}

// WriteFragmented 将消息按 fragmentSize 切分为多帧（首帧 + 若干 Continuation 帧）写出。
func (c *Conn) WriteFragmented(op lab01_framing.Opcode, payload []byte, fragmentSize int) error {
	if op != lab01_framing.OpText && op != lab01_framing.OpBinary {
		return ErrInvalidMessageType
	}
	if fragmentSize <= 0 || len(payload) <= fragmentSize {
		return c.WriteMessage(op, payload)
	}

	c.writeMsgLock.Lock()
	defer c.writeMsgLock.Unlock()
	if err := c.safeWriteFrame(false, op, payload[:fragmentSize]); err != nil {
		return err
	}
	writeLen := fragmentSize
	for ; writeLen+fragmentSize < len(payload); writeLen += fragmentSize {
		if err := c.safeWriteFrame(false, lab01_framing.OpContinuation, payload[writeLen:writeLen+fragmentSize]); err != nil {
			return err
		}
	}
	return c.safeWriteFrame(true, lab01_framing.OpContinuation, payload[writeLen:])
}

// Ping 发送一条携带可选载荷（<= 125B）的 Ping 控制帧。
func (c *Conn) Ping(payload []byte) error {
	return c.safeWriteFrame(true, lab01_framing.OpPing, payload)
}

// Pong 发送一条携带可选载荷（<= 125B）的 Pong 控制帧。
func (c *Conn) Pong(payload []byte) error {
	return c.safeWriteFrame(true, lab01_framing.OpPong, payload)
}

// Close 发起优雅关闭握手（发送 Close 帧并关闭底层连接），支持幂等调用。
func (c *Conn) Close(code CloseCode, reason string) error {
	if !c.connClosed.CompareAndSwap(false, true) {
		return nil
	}
	if !IsValidWireCloseCode(code) {
		code = CloseNormalClosure
	}
	var err error
	if c.frameLock.TryLock() {
		if netconn, ok := c.rwc.(net.Conn); ok {
			_ = netconn.SetWriteDeadline(time.Now().Add(50 * time.Millisecond))
		}
		err = c.framer.WriteFrame(lab01_framing.Frame{
			FIN:     true,
			Opcode:  lab01_framing.OpClose,
			Payload: FormatClosePayload(code, reason),
		})
		c.frameLock.Unlock()
	}
	_ = c.rwc.Close()
	return err
}

// SetReadLimit 动态调整单条重组消息的最大字节数上限。
func (c *Conn) SetReadLimit(limit int64) {
	if limit > 0 {
		c.readLimit.Store(limit)
	}
}

// SetPongHandler 注册收到 Pong 控制帧时的回调函数。
func (c *Conn) SetPongHandler(fn func(payload []byte)) {
	c.pongMu.Lock()
	c.onPong = fn
	c.pongMu.Unlock()
}
