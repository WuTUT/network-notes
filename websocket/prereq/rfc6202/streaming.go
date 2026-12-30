package rfc6202

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
)

// StreamEvent 表示 HTTP Streaming 推送的一条事件记录。
type StreamEvent struct {
	Data       string
	ReceivedAt time.Time
}

// StreamingBroker 演示 RFC 6202 Section 3 定义的 HTTP Streaming 服务端。
//
// 核心特点（与 Long Polling 的本质区别）：
//   - 客户端只发「一次」HTTP GET 请求；
//   - 服务端不设 Content-Length（Go net/http 会自动启用 Transfer-Encoding: chunked）；
//   - 服务端每次有新数据，就写入一段按行/空行定界的文本（类似 SSE 的 "data: ...\n\n"），
//     并立刻调用 flusher.Flush() 把数据从用户态缓冲区强行推入 TCP Socket；
//   - 整个 HTTP 响应保持打开状态，直到服务端主动结束或客户端断开。
type StreamingBroker struct {
	mu      sync.Mutex
	clients map[chan string]struct{}
}

// NewStreamingBroker 创建一个 HTTP Streaming 广播代理。
func NewStreamingBroker() *StreamingBroker {
	return &StreamingBroker{
		clients: make(map[chan string]struct{}),
	}
}

// Publish 向所有已连接的流式客户端广播一条消息。
func (s *StreamingBroker) Publish(payload string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for ch := range s.clients {
		select {
		case ch <- payload:
		default:
			// 慢消费者保护：队列满则跳过，避免阻塞其他客户端
		}
	}
}

// CloseAll 主动结束所有流式 HTTP 响应（演示服务端关闭流，发送 chunked 结束符 "0\r\n\r\n"）。
func (s *StreamingBroker) CloseAll() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for ch := range s.clients {
		close(ch)
		delete(s.clients, ch)
	}
}

// ServeHTTP 处理客户端的 GET /stream 长连接流式响应。
func (s *StreamingBroker) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	// RFC 6202 Section 3.1 & 5.3 关键响应头：
	// 1. text/event-stream (或 text/plain)：告知客户端/浏览器这是流式文本
	// 2. Cache-Control: no-cache：禁止代理缓存
	// 3. X-Accel-Buffering: no：告知 Nginx 等反向代理关闭响应缓冲
	// 4. 不设置 Content-Length -> Go 自动使用 Transfer-Encoding: chunked！
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")

	ch := make(chan string, 16)
	s.mu.Lock()
	s.clients[ch] = struct{}{}
	s.mu.Unlock()

	defer func() {
		s.mu.Lock()
		if _, exists := s.clients[ch]; exists {
			delete(s.clients, ch)
		}
		s.mu.Unlock()
	}()

	// 先发一个响应头并立刻 Flush，让客户端立刻确认流已建立
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	for {
		select {
		case msg, ok := <-ch:
			if !ok {
				// 服务端主动关闭流，函数返回时 Go 自动写入 chunked 终止块 "0\r\n\r\n"
				return
			}
			// 使用应用层定界符（类似 SSE：每条消息以 "data: <payload>\n\n" 结尾），
			// 因为 HTTP Streaming 底层只是字节流，接收端必须靠定界符切分消息！
			_, err := fmt.Fprintf(w, "data: %s\n\n", msg)
			if err != nil {
				return
			}
			// 极其关键：如果不调用 Flush()，数据会卡在 Go 的 bufio.Writer 缓冲里发不出去！
			flusher.Flush()

		case <-r.Context().Done():
			return
		}
	}
}

// ReadStreamClient 客户端只发起一次 HTTP GET，持续按行解析服务端推过来的分块数据。
func ReadStreamClient(ctx context.Context, client *http.Client, streamURL string) ([]StreamEvent, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, streamURL, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	var events []StreamEvent
	scanner := bufio.NewScanner(resp.Body)
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "data: ") {
			events = append(events, StreamEvent{
				Data:       strings.TrimPrefix(line, "data: "),
				ReceivedAt: time.Now(),
			})
		}
	}
	if err := scanner.Err(); err != nil && err != io.EOF {
		return events, err
	}
	return events, nil
}

// NewBufferingProxy 模拟 RFC 6202 Section 3.2 & 5.3 中最臭名昭著的「带缓冲中间代理」。
//
// 很多老旧企业代理、安全网关或默认配置下的反向代理，会试图先「收完整个 HTTP 响应体」
// （例如为了杀毒扫描或 gzip 压缩）再一次性转发给客户端。
// 这对于 HTTP Streaming 是毁灭性的：所有实时推送的事件都会被死死卡在代理内存里，
// 直到上游连接关闭才一股脑全吐出来，实时性彻底归零！
func NewBufferingProxy(upstreamURL string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		resp, err := http.Get(upstreamURL)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		defer resp.Body.Close()

		// 致命操作：先 io.ReadAll 把整个响应体全攒进内存，再转发给客户端！
		body, err := io.ReadAll(resp.Body)
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadGateway)
			return
		}
		for k, vals := range resp.Header {
			for _, v := range vals {
				w.Header().Add(k, v)
			}
		}
		w.WriteHeader(resp.StatusCode)
		_, _ = w.Write(body)
	})
}
