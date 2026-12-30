package lab04_concurrency

import (
	"fmt"
	"network-labs/websocket/lab03_conn"
	"sync"
	"sync/atomic"
	"time"
)

// Peer 封装生产级全双工 WebSocket 连接：内置独立读写泵、有界发送队列（背压）与心跳探活监控。
type Peer struct {
	cfg       *PeerConfig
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

	peer := &Peer{
		cfg:      &cfg,
		conn:     conn,
		msgQueue: make(chan Message, cfg.SendQueueSize),
		stopCh:   make(chan struct{}),
		doneCh:   make(chan struct{}),
	}
	if cfg.PingInterval > 0 {
		if cfg.PongTimeout <= 0 {
			cfg.PongTimeout = cfg.PingInterval * 2
		}
		conn.SetPongHandler(peer.onPong)
	}

	return peer
}

func (p *Peer) readPump() {
	fmt.Printf("read pump start %p\n", p)
	defer p.wg.Done()
	for {
		opcode, msg, err := p.conn.ReadMessage()
		if err == nil {
			p.cfg.OnMessage(Message{
				Opcode:  opcode,
				Payload: msg,
			})
		} else {
			p.errMutex.Lock()
			if p.fstErr == nil {
				p.fstErr = err
			}
			p.errMutex.Unlock()
			p.stopAll()
			fmt.Printf("read pump %p return %v\n", p, err)
			return
		}
	}
}

func (p *Peer) writePump() {
	fmt.Printf("write pump %p start\n", p)
	defer p.wg.Done()
	for {
		select {
		case msg := <-p.msgQueue:
			err := p.conn.WriteMessage(msg.Opcode, msg.Payload)
			if err != nil {
				p.errMutex.Lock()
				if p.fstErr == nil {
					p.fstErr = err
				}
				p.errMutex.Unlock()
				p.stopAll()
				fmt.Printf("write pump %p return %v\n", p, err)
				return
			}
		case <-p.stopCh:
			fmt.Printf("write pump %p return by stopCh\n", p)
			return
		}
	}
}

func (p *Peer) onPong(payload []byte) {
	p.lastPong.Store(time.Now().UnixNano())
	// fmt.Printf("heartbeat %p pong at %v\n", p, p.lastPong)
}

func (p *Peer) heartbeat() {
	// fmt.Printf("heartbeat %p start inter %v\n", p, p.cfg.PingInterval)
	defer p.wg.Done()

	ticker := time.NewTicker(p.cfg.PingInterval)
	defer ticker.Stop()
	p.lastPong.Store(time.Now().UnixNano())
	for {
		select {
		case t := <-ticker.C:
			// fmt.Printf("heartbeat %p ping at %v\n", p, t)
			if t.Sub(time.Unix(0, p.lastPong.Load())) >= p.cfg.PongTimeout {

				p.errMutex.Lock()
				if p.fstErr == nil {
					p.fstErr = ErrHeartbeatTimeout
				}
				p.errMutex.Unlock()
				// fmt.Printf("hearbeat %p return by dur %v >= timeout %v\n", p, t.Sub(p.lastPong), p.cfg.PongTimeout)
				p.Close(lab03_conn.CloseNormalClosure, "heartbeat timeout")
				return
			}
			p.conn.Ping(nil)
		case <-p.stopCh:
			fmt.Printf("hearbeat %p return by stopCh\n", p)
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
			close(p.doneCh)
		}()
	})

}

// Close 幂等触发优雅关闭，并通知所有内部协程安全退出。
func (p *Peer) Close(code lab03_conn.CloseCode, reason string) error {
	var err error
	p.closeOnce.Do(
		func() {
			p.stopAll()
			fmt.Printf("graceful closed %p\n", p)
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
