package rfc6202

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"
)

// TestLongPolling_RealTimePushAndTimeout 演示 RFC 6202 Section 2.1：
// 1. 客户端发起 GET 挂起等待；服务端 60ms 后推消息，客户端立刻收到（低延迟）；
// 2. 服务端不再推消息，客户端挂起满 150ms 后收到服务端主动返回的「优雅超时」响应。
func TestLongPolling_RealTimePushAndTimeout(t *testing.T) {
	broker := NewLongPollBroker(150 * time.Millisecond)
	srv := httptest.NewServer(broker)
	defer srv.Close()

	client := srv.Client()
	ctx := context.Background()

	// 场景 1：服务端在 60ms 后推送一条消息
	go func() {
		time.Sleep(60 * time.Millisecond)
		broker.Publish("stock: AAPL = 210.5")
	}()

	start := time.Now()
	resp1, err := PollOnce(ctx, client, srv.URL, 0)
	elapsed1 := time.Since(start)
	if err != nil {
		t.Fatalf("first poll failed: %v", err)
	}
	if resp1.TimedOut || len(resp1.Messages) != 1 {
		t.Fatalf("expected 1 message without timeout, got %+v", resp1)
	}
	t.Logf("[Long Polling 实时到达] 耗时=%v, 收到消息: seq=%d payload=%q",
		elapsed1.Round(time.Millisecond), resp1.Messages[0].Seq, resp1.Messages[0].Payload)

	// 场景 2：无新消息，等待达到 150ms 优雅超时
	lastSeq := resp1.Messages[0].Seq
	start2 := time.Now()
	resp2, err := PollOnce(ctx, client, srv.URL, lastSeq)
	elapsed2 := time.Since(start2)
	if err != nil {
		t.Fatalf("second poll failed: %v", err)
	}
	if !resp2.TimedOut || len(resp2.Messages) != 0 {
		t.Fatalf("expected timeout with 0 messages, got %+v", resp2)
	}
	t.Logf("[Long Polling 优雅超时] 耗时=%v, timed_out=%v (避免代理报 504)",
		elapsed2.Round(time.Millisecond), resp2.TimedOut)
}

// TestLongPolling_GapWindowNoMessageLoss 演示 RFC 6202 Section 2.2 的经典痛点与解法：
// 当客户端刚收到第 1 次响应、还没来得及发起第 2 次 GET 请求的「空窗期」内，
// 服务端连续发了 2 条消息。依靠 Seq 游标与服务端队列，第 2 次请求立刻批量取回这 2 条消息，一条不丢！
func TestLongPolling_GapWindowNoMessageLoss(t *testing.T) {
	broker := NewLongPollBroker(300 * time.Millisecond)
	srv := httptest.NewServer(broker)
	defer srv.Close()

	client := srv.Client()
	ctx := context.Background()

	// 第 1 条消息到达
	broker.Publish("msg-1")
	resp1, err := PollOnce(ctx, client, srv.URL, 0)
	if err != nil || len(resp1.Messages) != 1 {
		t.Fatalf("expected msg-1, got resp=%+v err=%v", resp1, err)
	}
	lastSeq := resp1.Messages[0].Seq

	// === 模拟「空窗期」：此时没有任何活跃的 HTTP GET 请求在挂起！ ===
	broker.Publish("msg-2 (during gap)")
	broker.Publish("msg-3 (during gap)")

	// 客户端处理完 msg-1 后发起下一次长轮询，携带 after=1
	start := time.Now()
	resp2, err := PollOnce(ctx, client, srv.URL, lastSeq)
	if err != nil {
		t.Fatalf("second poll failed: %v", err)
	}
	if len(resp2.Messages) != 2 {
		t.Fatalf("expected 2 buffered messages, got %d: %+v", len(resp2.Messages), resp2.Messages)
	}
	t.Logf("[Long Polling 空窗期批量补齐] 立刻返回(耗时=%v), 一次取回 %d 条消息: %q, %q",
		time.Since(start).Round(time.Millisecond),
		len(resp2.Messages), resp2.Messages[0].Payload, resp2.Messages[1].Payload)
}

// TestHTTPStreaming_DirectFlushedChunks 演示 RFC 6202 Section 3.1：
// 客户端只发「1 次」HTTP GET 请求，服务端分 3 次推送事件（每次间隔 50ms），
// 客户端在响应尚未关闭时就逐条实时收到每条事件！
func TestHTTPStreaming_DirectFlushedChunks(t *testing.T) {
	broker := NewStreamingBroker()
	srv := httptest.NewServer(broker)
	defer srv.Close()

	var publishTimes [3]time.Time
	go func() {
		// 稍等客户端建立流连接
		time.Sleep(30 * time.Millisecond)
		for i := 0; i < 3; i++ {
			publishTimes[i] = time.Now()
			broker.Publish("chunk-" + string(rune('1'+i)))
			time.Sleep(50 * time.Millisecond)
		}
		broker.CloseAll()
	}()

	events, err := ReadStreamClient(context.Background(), srv.Client(), srv.URL)
	if err != nil {
		t.Fatalf("streaming client error: %v", err)
	}
	if len(events) != 3 {
		t.Fatalf("expected 3 events, got %d", len(events))
	}

	// 验证每条事件几乎是实时到达的（接收时间与发送时间差 < 40ms），而不是等流关闭后一起到达！
	for i, ev := range events {
		lag := ev.ReceivedAt.Sub(publishTimes[i])
		t.Logf("[HTTP Streaming 直连实时到达] event=%q, 端到端延迟=%v", ev.Data, lag.Round(time.Millisecond))
		if lag > 40*time.Millisecond {
			t.Errorf("event %d arrived too late (%v); expected real-time streaming", i, lag)
		}
	}
}

// TestHTTPStreaming_BufferingProxyPitfall 演示 RFC 6202 Section 3.2 & 5.3 的致命陷阱：
// 当上游 HTTP Streaming 经过一个「缓冲型中间代理」时，第 1 条事件会被死死憋在代理内存里，
// 直到整个流关闭（150ms+ 后）才和第 2、3 条一起吐给客户端！
func TestHTTPStreaming_BufferingProxyPitfall(t *testing.T) {
	broker := NewStreamingBroker()
	upstream := httptest.NewServer(broker)
	defer upstream.Close()

	proxy := httptest.NewServer(NewBufferingProxy(upstream.URL))
	defer proxy.Close()

	var firstPublishedAt time.Time
	go func() {
		time.Sleep(30 * time.Millisecond)
		firstPublishedAt = time.Now()
		broker.Publish("event-1")
		time.Sleep(60 * time.Millisecond)
		broker.Publish("event-2")
		time.Sleep(60 * time.Millisecond)
		broker.Publish("event-3")
		time.Sleep(40 * time.Millisecond)
		broker.CloseAll()
	}()

	events, err := ReadStreamClient(context.Background(), proxy.Client(), proxy.URL)
	if err != nil {
		t.Fatalf("streaming via proxy error: %v", err)
	}
	if len(events) != 3 {
		t.Fatalf("expected 3 events, got %d", len(events))
	}

	firstLag := events[0].ReceivedAt.Sub(firstPublishedAt)
	spread := events[2].ReceivedAt.Sub(events[0].ReceivedAt)
	t.Logf("[HTTP Streaming 遭遇缓冲代理] event-1 被延迟了 %v 才收到！全部 3 条几乎在同一瞬间到达(时间跨度=%v)",
		firstLag.Round(time.Millisecond), spread.Round(time.Millisecond))

	// 验证第 1 条确实被代理憋住了（延迟 >= 120ms），彻底丧失了实时性
	if firstLag < 120*time.Millisecond {
		t.Errorf("expected buffering proxy to delay event-1 by >=120ms, got %v", firstLag)
	}
}
