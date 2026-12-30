package lab07_hub

import (
	"context"

	"network-labs/websocket/lab03_conn"
	"network-labs/websocket/lab04_concurrency"
)

// Hub 管理多条并发 WebSocket Peer 的生命周期、房间订阅扇出、慢消费者自动摘除与优雅停服（Graceful Drain）。
type Hub struct{}

// NewHub 创建一个多房间广播网关实例。
func NewHub(cfg HubConfig) *Hub {
	panic(ErrNotImplemented)
}

// Register 将新连接包装为 Peer 并启动，登记到 Hub 中；
// 若 Hub 已进入 Drain 阶段返回 ErrHubDraining，超上限返回 ErrMaxClientsReached。
func (h *Hub) Register(clientID string, conn *lab03_conn.Conn) (*lab04_concurrency.Peer, error) {
	return nil, ErrNotImplemented
}

// Unregister 将客户端从 Hub 及其加入的所有房间中注销（幂等）。
func (h *Hub) Unregister(clientID string) {
	panic(ErrNotImplemented)
}

// Join 将已注册客户端加入指定房间（若客户端不存在返回 ErrClientNotFound）。
func (h *Hub) Join(clientID, room string) error {
	return ErrNotImplemented
}

// Leave 将客户端移出指定房间（房间变空时应及时清理空 map 防止内存泄漏）。
func (h *Hub) Leave(clientID, room string) {
	panic(ErrNotImplemented)
}

// Broadcast 向指定房间内所有成员扇出消息，返回成功入队的客户端数量。
// 遇到 ErrSlowConsumer 的慢消费者必须被自动摘除关闭，且绝不能阻塞其他健康成员！
func (h *Hub) Broadcast(room string, msg lab04_concurrency.Message) int {
	panic(ErrNotImplemented)
}

// Drain 进入优雅停服阶段：停止接受新 Register，向全部在线客户端发送 Close(1001 Going Away)，
// 并等待所有 Peer.Done() 退出（或 ctx 超时返回 ctx.Err()）。
func (h *Hub) Drain(ctx context.Context) error {
	return ErrNotImplemented
}

// Stats 返回当前在线客户端数、非空房间数及累计慢消费者摘除计数。
func (h *Hub) Stats() HubStats {
	panic(ErrNotImplemented)
}
