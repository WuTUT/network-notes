package lab04_concurrency

import (
	"sync"
	"sync/atomic"
	"time"

	"network-labs/websocket/lab03_conn"
)

// Peer 封装生产级全双工 WebSocket 连接：内置独立读写泵、有界发送队列（背压）与心跳探活监控。
type Peer struct {
	cfg       PeerConfig
	conn      *lab03_conn.Conn
	msgQueue  chan Message
	stopCh    chan struct{}
	wg        sync.WaitGroup
	fstErr    error
	errMutex  sync.Mutex
	doneCh    chan struct{}
	startOnce sync.Once
	closeOnce sync.Once
	stopOnce  sync.Once
	lastPong  atomic.Int64
}

// NewPeer 将一个已建立的 Lab 3 Conn 包装为支持并发发送、背压保护与心跳探活的 Peer。
func NewPeer(conn *lab03_conn.Conn, cfg PeerConfig) *Peer {
	if cfg.SendQueueSize <= 0 {
		cfg.SendQueueSize = DefaultSendQueueSize
	}
	if cfg.PingInterval > 0 && cfg.PongTimeout <= 0 {
		cfg.PongTimeout = cfg.PingInterval * 2
	}

	peer := &Peer{
		cfg:      cfg,
		conn:     conn,
		msgQueue: make(chan Message, cfg.SendQueueSize),
		stopCh:   make(chan struct{}),
		doneCh:   make(chan struct{}),
	}
	if cfg.PingInterval > 0 {
		conn.SetPongHandler(peer.onPong)
	}
	return peer
}

func (p *Peer) recordErr(err error) {
	if err == nil {
		return
	}
	p.errMutex.Lock()
	if p.fstErr == nil {
		p.fstErr = err
	}
	p.errMutex.Unlock()
}

func (p *Peer) readPump() {
	defer p.wg.Done()
	for {
		opcode, msg, err := p.conn.ReadMessage()
		if err != nil {
			p.recordErr(err)
			p.stopAll()
			return
		}
		if p.cfg.OnMessage != nil {
			p.cfg.OnMessage(Message{
				Opcode:  opcode,
				Payload: msg,
			})
		}
	}
}

func (p *Peer) writePump() {
	defer p.wg.Done()
	for {
		select {
		case msg := <-p.msgQueue:
			if err := p.conn.WriteMessage(msg.Opcode, msg.Payload); err != nil {
				p.recordErr(err)
				p.stopAll()
				return
			}
		case <-p.stopCh:
			return
		}
	}
}

func (p *Peer) onPong(_ []byte) {
	p.lastPong.Store(time.Now().UnixNano())
}

func (p *Peer) heartbeat() {
	defer p.wg.Done()

	ticker := time.NewTicker(p.cfg.PingInterval)
	defer ticker.Stop()
	p.lastPong.Store(time.Now().UnixNano())

	for {
		select {
		case t := <-ticker.C:
			if t.Sub(time.Unix(0, p.lastPong.Load())) >= p.cfg.PongTimeout {
				p.recordErr(ErrHeartbeatTimeout)
				_ = p.Close(lab03_conn.CloseGoingAway, "heartbeat timeout")
				return
			}
			_ = p.conn.Ping(nil)
		case <-p.stopCh:
			return
		}
	}
}

// Start 启动内部读泵、写泵与可选的心跳监控协程。
func (p *Peer) Start() {
	p.startOnce.Do(func() {
		p.wg.Add(2)
		go p.readPump()
		go p.writePump()
		if p.cfg.PingInterval > 0 {
			p.wg.Add(1)
			go p.heartbeat()
		}
	})
}

// Send 以非阻塞方式将消息放入有界出站队列，支持任意多协程并发调用。
// 若队列已满，立即返回 ErrSlowConsumer；若 Peer 已关闭，返回 ErrPeerClosed。
func (p *Peer) Send(msg Message) error {
	select {
	case <-p.stopCh:
		return ErrPeerClosed
	default:
	}

	select {
	case <-p.stopCh:
		return ErrPeerClosed
	case p.msgQueue <- msg:
		return nil
	default:
		return ErrSlowConsumer
	}
}

func (p *Peer) stopAll() {
	p.stopOnce.Do(func() {
		close(p.stopCh)
		go func() {
			p.wg.Wait()
			if p.cfg.OnClose != nil {
				p.cfg.OnClose(p.Err())
			}
			close(p.doneCh)
		}()
	})
}

// Close 幂等触发优雅关闭，并通知所有内部协程安全退出。
func (p *Peer) Close(code lab03_conn.CloseCode, reason string) error {
	var err error
	p.closeOnce.Do(func() {
		p.stopAll()
		err = p.conn.Close(code, reason)
	})
	return err
}

// Done 返回一个只读通道；当且仅当 Peer 内部所有读写/心跳协程彻底退出后该通道才会被关闭。
func (p *Peer) Done() <-chan struct{} {
	return p.doneCh
}

// Err 返回导致 Peer 终止的根因错误（例如 ErrHeartbeatTimeout、*lab03_conn.CloseError 等）。
func (p *Peer) Err() error {
	p.errMutex.Lock()
	defer p.errMutex.Unlock()
	return p.fstErr
}
