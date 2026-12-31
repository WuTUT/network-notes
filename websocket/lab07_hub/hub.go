package lab07_hub

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"

	"network-labs/websocket/lab03_conn"
	"network-labs/websocket/lab04_concurrency"
)

type clientIdSet map[string]struct{}
type roomIdSet map[string]struct{}

// Hub 管理多条并发 WebSocket Peer 的生命周期、房间订阅扇出、慢消费者自动摘除与优雅停服（Graceful Drain）。
type Hub struct {
	cfg         *HubConfig
	mu          sync.RWMutex
	clients     map[string]*lab04_concurrency.Peer
	rooms       map[string]clientIdSet
	clientRooms map[string]roomIdSet
	drain       bool
	evictedSlow atomic.Int64
}

// NewHub 创建一个多房间广播网关实例。
func NewHub(cfg HubConfig) *Hub {
	if cfg.MaxClients <= 0 {
		cfg.MaxClients = DefaultMaxClients
	}
	if cfg.SendQueueSize <= 0 {
		cfg.SendQueueSize = DefaultSendQueueSize
	}
	return &Hub{
		cfg:         &cfg,
		clients:     make(map[string]*lab04_concurrency.Peer),
		rooms:       make(map[string]clientIdSet),
		clientRooms: make(map[string]roomIdSet),
	}
}

// Register 将新连接包装为 Peer 并启动，登记到 Hub 中；
// 若 Hub 已进入 Drain 阶段返回 ErrHubDraining，超上限返回 ErrMaxClientsReached。
func (h *Hub) Register(clientID string, conn *lab03_conn.Conn) (*lab04_concurrency.Peer, error) {
	h.mu.Lock()
	if h.drain {
		h.mu.Unlock()
		return nil, ErrHubDraining
	}
	if _, ok := h.clients[clientID]; ok {
		h.mu.Unlock()
		return nil, ErrDuplicateClient
	}

	if len(h.clients) >= h.cfg.MaxClients {
		h.mu.Unlock()
		return nil, ErrMaxClientsReached
	}
	var peer *lab04_concurrency.Peer
	peer = lab04_concurrency.NewPeer(conn, lab04_concurrency.PeerConfig{
		SendQueueSize: h.cfg.SendQueueSize,
		PingInterval:  h.cfg.PingInterval,
		PongTimeout:   h.cfg.PongTimeout,
		OnMessage:     nil,
		OnClose:       func(err error) { h.removeClient(clientID, peer) },
	})

	h.clients[clientID] = peer
	h.clientRooms[clientID] = make(roomIdSet)
	h.mu.Unlock()
	peer.Start()
	return peer, nil
}

func (h *Hub) removeClient(clientID string, expectPeer *lab04_concurrency.Peer) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	peer, ok := h.clients[clientID]
	if expectPeer != nil && peer != expectPeer {
		return false
	}
	if ok {
		delete(h.clients, clientID)
		roomIdSet := h.clientRooms[clientID]
		for roomId := range roomIdSet {
			delete(h.rooms[roomId], clientID)
			if len(h.rooms[roomId]) == 0 {
				delete(h.rooms, roomId)
			}
		}
		delete(h.clientRooms, clientID)
		return true
	}
	return false
}

// Unregister 将客户端从 Hub 及其加入的所有房间中注销（幂等）。
func (h *Hub) Unregister(clientID string) {
	h.removeClient(clientID, nil)
}

// Join 将已注册客户端加入指定房间（若客户端不存在返回 ErrClientNotFound）。
func (h *Hub) Join(clientID, room string) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.clients[clientID]; !ok {
		return ErrClientNotFound
	}
	_, ok := h.rooms[room]
	if !ok {
		h.rooms[room] = make(clientIdSet)
	}
	h.rooms[room][clientID] = struct{}{}
	h.clientRooms[clientID][room] = struct{}{}
	return nil
}

// Leave 将客户端移出指定房间（房间变空时应及时清理空 map 防止内存泄漏）。
func (h *Hub) Leave(clientID, room string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if _, ok := h.clients[clientID]; !ok {
		return
	}
	delete(h.rooms[room], clientID)
	if len(h.rooms[room]) == 0 {
		delete(h.rooms, room)
	}
	delete(h.clientRooms[clientID], room)
}

// Broadcast 向指定房间内所有成员扇出消息，返回成功入队的客户端数量。
// 遇到 ErrSlowConsumer 的慢消费者必须被自动摘除关闭，且绝不能阻塞其他健康成员！
func (h *Hub) Broadcast(room string, msg lab04_concurrency.Message) int {
	var clients []string
	var peers []*lab04_concurrency.Peer
	h.mu.RLock()
	for clientIds := range h.rooms[room] {
		clients = append(clients, clientIds)
		peers = append(peers, h.clients[clientIds])
	}
	h.mu.RUnlock()
	sendCnt := 0
	for i := 0; i < len(peers); i++ {
		peer := peers[i]
		clientID := clients[i]
		err := peer.Send(msg)
		if err == nil {
			sendCnt += 1
		} else {
			if errors.Is(err, lab04_concurrency.ErrSlowConsumer) {
				if h.removeClient(clientID, peer) {
					h.evictedSlow.Add(1)
				}
				peer.Close(lab03_conn.CloseGoingAway, "slow consumer")
			}
		}
	}
	return sendCnt
}

// Drain 进入优雅停服阶段：停止接受新 Register，向全部在线客户端发送 Close(1001 Going Away)，
// 并等待所有 Peer.Done() 退出（或 ctx 超时返回 ctx.Err()）。
func (h *Hub) Drain(ctx context.Context) error {
	h.mu.Lock()
	h.drain = true
	var peers []*lab04_concurrency.Peer
	for _, peer := range h.clients {
		peers = append(peers, peer)
	}
	h.mu.Unlock()

	for _, peer := range peers {
		peer.Close(lab03_conn.CloseGoingAway, "server shutting down")
	}

	for _, peer := range peers {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-peer.Done():
		}
	}
	return nil

}

// Stats 返回当前在线客户端数、非空房间数及累计慢消费者摘除计数。
func (h *Hub) Stats() (stats HubStats) {
	h.mu.RLock()
	defer h.mu.RUnlock()

	stats.Clients = len(h.clients)
	stats.Rooms = len(h.rooms)
	stats.EvictedSlow = h.evictedSlow.Load()
	return
}
