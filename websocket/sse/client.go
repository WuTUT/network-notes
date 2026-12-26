package sse

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// ErrPermanentStop 表示服务端返回了 HTTP 204 No Content（按 WHATWG §9.2 规范永久停止，禁止重连）。
var ErrPermanentStop = errors.New("sse: server returned 204 No Content (stop reconnecting)")

// Client 实现符合 WHATWG HTML Standard §9.2 规范的 Go SSE 客户端，支持：
//   - 自动解析 event / data / id / retry 与忽略注释行
//   - 断线自动重连，并在重连请求头自动携带 Last-Event-ID
//   - 遵守服务端下发的 retry: 毫秒延迟，以及 204 No Content / 4xx 停止重连规范
//   - 通过 context.Context 实现实时取消（无论是正在流式读取，还是在重连等待中）
type Client struct {
	HTTPClient       *http.Client
	DefaultRetry     time.Duration // 服务端未下发 retry: 时的默认重连间隔（规范常见默认 3s）
	MaxReconnects    int           // 最大重连次数保护（0 表示不限）
	OnReconnect      func(attempt int, lastEventID string, wait time.Duration)
	LastEventID      string
	ReconnectsDone   int
}

// NewClient 创建一个带合理默认值的 SSE 客户端。
func NewClient(httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = &http.Client{}
	}
	return &Client{
		HTTPClient:    httpClient,
		DefaultRetry:  3 * time.Second,
		MaxReconnects: 5,
	}
}

// Subscribe 连接到 SSE 端点并持续回调 onEvent，直到：
//   - 回调返回 stop=true（例如收到业务结束事件 EventDone），返回 nil；
//   - ctx 被调用方取消，立刻断开底层 HTTP 连接并返回 ctx.Err()；
//   - 服务端返回 204 No Content（返回 ErrPermanentStop）或 4xx 不可恢复错误；
//   - 超过 MaxReconnects 重连上限。
func (c *Client) Subscribe(ctx context.Context, url string, onEvent func(Event) (stop bool, err error)) error {
	retryWait := c.DefaultRetry

	for {
		// 1. 构造带 ctx 的 HTTP GET 请求；当 ctx 取消时，Go 会自动中断底层 TCP 连接！
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return err
		}
		req.Header.Set("Accept", "text/event-stream")
		req.Header.Set("Cache-Control", "no-cache")
		// WHATWG §9.2 断点续传核心：如果已有上次成功的事件 ID，重连必须带上 Last-Event-ID！
		if c.LastEventID != "" {
			req.Header.Set("Last-Event-ID", c.LastEventID)
		}

		resp, err := c.HTTPClient.Do(req)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			// 网络抖动错误：进入重连等待
			if err := c.waitReconnect(ctx, retryWait); err != nil {
				return err
			}
			continue
		}

		// 2. 按 WHATWG §9.2 规范处理 HTTP 状态码与 Content-Type
		if resp.StatusCode == http.StatusNoContent {
			_ = resp.Body.Close()
			return ErrPermanentStop
		}
		if resp.StatusCode >= 400 && resp.StatusCode < 500 {
			_ = resp.Body.Close()
			return fmt.Errorf("sse: fatal client error HTTP %d (will not reconnect)", resp.StatusCode)
		}
		if resp.StatusCode != http.StatusOK {
			_ = resp.Body.Close()
			if err := c.waitReconnect(ctx, retryWait); err != nil {
				return err
			}
			continue
		}
		ct := resp.Header.Get("Content-Type")
		if !strings.HasPrefix(strings.ToLower(ct), "text/event-stream") {
			_ = resp.Body.Close()
			return fmt.Errorf("sse: invalid Content-Type %q (expected text/event-stream)", ct)
		}

		// 3. 流式解码事件
		dec := NewDecoder(resp.Body)
		dec.LastEventID = c.LastEventID

		var readErr error
		var stopped bool
		for {
			ev, err := dec.Next()
			// 同步最新的 LastEventID 和服务端下发的 retry 时间
			c.LastEventID = dec.LastEventID
			if dec.RetryMillis > 0 {
				retryWait = time.Duration(dec.RetryMillis) * time.Millisecond
			}

			if err != nil {
				readErr = err
				break
			}
			stop, cbErr := onEvent(ev)
			if cbErr != nil {
				_ = resp.Body.Close()
				return cbErr
			}
			if stop {
				stopped = true
				break
			}
		}
		_ = resp.Body.Close()

		// 业务层明确收到结束标志（如 LLM 的 EventDone），正常退出，不重连！
		if stopped {
			return nil
		}
		// 若是用户主动取消了 ctx，立刻退出，不重连！
		if ctx.Err() != nil {
			return ctx.Err()
		}

		// 4. 走到这里说明流意外中断（EOF 或网络读错误），按规范等待 retryWait 后自动重连！
		if readErr == io.EOF || readErr != nil {
			if err := c.waitReconnect(ctx, retryWait); err != nil {
				return err
			}
		}
	}
}

func (c *Client) waitReconnect(ctx context.Context, wait time.Duration) error {
	if c.MaxReconnects > 0 && c.ReconnectsDone >= c.MaxReconnects {
		return fmt.Errorf("sse: exceeded max reconnect attempts (%d)", c.MaxReconnects)
	}
	c.ReconnectsDone++
	if c.OnReconnect != nil {
		c.OnReconnect(c.ReconnectsDone, c.LastEventID, wait)
	}

	timer := time.NewTimer(wait)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
