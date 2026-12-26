package rfc6202

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"time"
)

// Message 表示服务端向客户端推送的一条带序号事件。
// 为什么必须带 Seq（单调递增序号）？
// 因为在 HTTP Long Polling 中，客户端收到一次响应、发起下一次请求之间存在「空窗期（Gap Window）」。
// 如果服务端没有序号 + 队列缓存，空窗期内产生的消息就会直接丢失（RFC 6202 Section 2.2）。
type Message struct {
	Seq     int64     `json:"seq"`
	Payload string    `json:"payload"`
	SentAt  time.Time `json:"sent_at"`
}

// LongPollResponse 是单次长轮询响应的 JSON 结构。
// 注意：RFC 6202 Section 2.2 指出，如果空窗期内积压了多条消息，
// 服务端应该在一次 HTTP 响应中把它们批量返回（批处理/合并），避免客户端反复重建请求。
type LongPollResponse struct {
	Messages []Message `json:"messages"`
	TimedOut bool      `json:"timed_out"`
}

// LongPollBroker 演示 RFC 6202 Section 2 定义的 HTTP Long Polling 服务端核心逻辑。
type LongPollBroker struct {
	mu       sync.Mutex
	nextSeq  int64
	history  []Message
	waiters  map[chan struct{}]struct{} // 所有正在挂起等待新消息的 HTTP 请求
	pollWait time.Duration              // 单次长轮询最大挂起超时（RFC 6202 Section 5.5 推荐优雅超时）
}

// NewLongPollBroker 创建一个长轮询消息代理。
func NewLongPollBroker(pollTimeout time.Duration) *LongPollBroker {
	return &LongPollBroker{
		waiters:  make(map[chan struct{}]struct{}),
		pollWait: pollTimeout,
	}
}

// Publish 服务端产生一条新消息，存入历史队列并唤醒所有正在挂起的长轮询连接。
func (b *LongPollBroker) Publish(payload string) Message {
	b.mu.Lock()
	b.nextSeq++
	msg := Message{
		Seq:     b.nextSeq,
		Payload: payload,
		SentAt:  time.Now(),
	}
	b.history = append(b.history, msg)

	// 唤醒所有挂起中的 HTTP 请求（广播通知：关闭 channel 让所有 select 立即返回）
	for ch := range b.waiters {
		close(ch)
		delete(b.waiters, ch)
	}
	b.mu.Unlock()
	return msg
}

// messagesAfter 返回所有 Seq > afterSeq 的未读消息（调用方需持有 b.mu）。
func (b *LongPollBroker) messagesAfterLocked(afterSeq int64) []Message {
	var out []Message
	for _, m := range b.history {
		if m.Seq > afterSeq {
			out = append(out, m)
		}
	}
	return out
}

// ServeHTTP 处理客户端的 GET /poll?after=<seq> 请求。
//
// 核心生命周期（对照 RFC 6202 Section 2.1）：
//  1. 先查队列：如果已经有 afterSeq 之后的新消息，立刻返回，不挂起！
//  2. 若暂无新消息：不立刻写响应，而是把当前 goroutine 挂起（hold），等待以下三件事之一发生：
//     - Publish() 推送了新消息 -> 立刻取出所有新消息，写 200 OK 并结束本次 HTTP 请求；
//     - 达到 pollWait 优雅超时 -> 主动返回 200 OK (timed_out: true)，防止中间代理报 504；
//     - 客户端主动断开连接 (r.Context().Done()) -> 立刻清理 waiter 防止内存泄漏。
func (b *LongPollBroker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	afterSeq, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)

	// RFC 6202 Section 5.3 & 5.4：禁止中间代理缓存长轮询响应
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")

	b.mu.Lock()
	if msgs := b.messagesAfterLocked(afterSeq); len(msgs) > 0 {
		b.mu.Unlock()
		_ = json.NewEncoder(w).Encode(LongPollResponse{Messages: msgs})
		return
	}

	// 没有新消息：注册一个唤醒 channel，开始挂起当前 HTTP 请求
	notify := make(chan struct{})
	b.waiters[notify] = struct{}{}
	b.mu.Unlock()

	timer := time.NewTimer(b.pollWait)
	defer timer.Stop()

	select {
	case <-notify:
		// 被 Publish 唤醒：取出 afterSeq 之后的所有新消息并结束本次 HTTP 响应
		b.mu.Lock()
		msgs := b.messagesAfterLocked(afterSeq)
		b.mu.Unlock()
		_ = json.NewEncoder(w).Encode(LongPollResponse{Messages: msgs})

	case <-timer.C:
		// 优雅超时（RFC 6202 Section 5.5）：主动回包，避免代理或浏览器报 504 Gateway Timeout
		b.removeWaiter(notify)
		_ = json.NewEncoder(w).Encode(LongPollResponse{TimedOut: true})

	case <-r.Context().Done():
		// 客户端断开，及时摘除 waiter 防止 goroutine/map 泄漏
		b.removeWaiter(notify)
	}
}

func (b *LongPollBroker) removeWaiter(ch chan struct{}) {
	b.mu.Lock()
	delete(b.waiters, ch)
	b.mu.Unlock()
}

// PollOnce 是客户端发起一次长轮询 GET 请求的辅助函数。
func PollOnce(ctx context.Context, client *http.Client, baseURL string, afterSeq int64) (LongPollResponse, error) {
	var respData LongPollResponse
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("%s?after=%d", baseURL, afterSeq), nil)
	if err != nil {
		return respData, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return respData, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return respData, fmt.Errorf("unexpected status: %d", resp.StatusCode)
	}
	if err := json.NewDecoder(resp.Body).Decode(&respData); err != nil {
		return respData, err
	}
	return respData, nil
}
