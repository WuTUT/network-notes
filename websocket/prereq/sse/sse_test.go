package sse

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestSSE_LLMFullLifecycle 演示完整的 LLM SSE 流式输出：
// 思考(thinking) -> 调工具(tool_call) -> 工具返回(tool_result) -> 思考 -> 逐 Token 输出 -> 结束(done)
// 同时验证：注释心跳自动忽略、多行 data 换行符无损还原、收到 done 后正常停止不重连。
func TestSSE_LLMFullLifecycle(t *testing.T) {
	llm := NewMockLLMServer(LLMServerConfig{TokenInterval: 10 * time.Millisecond})
	srv := httptest.NewServer(llm)
	defer srv.Close()

	client := NewClient(srv.Client())
	var (
		events     []Event
		answerText strings.Builder
	)

	err := client.Subscribe(context.Background(), srv.URL, func(ev Event) (bool, error) {
		events = append(events, ev)
		var p LLMPayload
		if err := json.Unmarshal([]byte(ev.Data), &p); err != nil {
			return false, err
		}

		switch ev.Type {
		case EventThinking:
			t.Logf("[id=%s][思考] %s", ev.ID, p.Text)
		case EventToolCall:
			t.Logf("[id=%s][调工具] %s(%s)", ev.ID, p.ToolName, p.ToolArgs)
		case EventToolResult:
			t.Logf("[id=%s][工具返回] %s => %s", ev.ID, p.ToolName, p.ToolOut)
		case EventToken:
			t.Logf("[id=%s][回答Token] %q", ev.ID, p.Text)
			answerText.WriteString(p.Text)
		case EventDone:
			t.Logf("[id=%s][结束] stop_cause=%s", ev.ID, p.StopCause)
			return true, nil // 收到 done 正常结束，不重连
		}
		return false, nil
	})
	if err != nil {
		t.Fatalf("Subscribe failed: %v", err)
	}
	if len(events) != 8 {
		t.Fatalf("expected 8 events, got %d", len(events))
	}
	if client.ReconnectsDone != 0 {
		t.Fatalf("expected 0 reconnects, got %d", client.ReconnectsDone)
	}
	wantAnswer := "北京今天天气晴朗，气温 22°C。\n适合出门散步！"
	if answerText.String() != wantAnswer {
		t.Fatalf("answer mismatch:\n got: %q\nwant: %q", answerText.String(), wantAnswer)
	}
}

// TestSSE_AutoReconnectWithLastEventID 演示 WHATWG §9.2 断点续传规范：
// 服务端在发完 id=3 (tool_result) 后模拟网络突然断链；
// 客户端自动等待服务端下发的 retry: 40ms，然后携带 Last-Event-ID: 3 自动重连；
// 服务端从 id=4 继续推完剩余思考与 Token，全程零丢失、零重复！
func TestSSE_AutoReconnectWithLastEventID(t *testing.T) {
	llm := NewMockLLMServer(LLMServerConfig{
		TokenInterval:    10 * time.Millisecond,
		RetryMillis:      40, // 服务端通过 retry: 40 指定重连间隔
		DropAfterEventID: 3,  // 在第 3 条事件后强行断开流！
	})
	srv := httptest.NewServer(llm)
	defer srv.Close()

	client := NewClient(srv.Client())
	client.OnReconnect = func(attempt int, lastID string, wait time.Duration) {
		t.Logf("[自动重连触发] 第 %d 次重连，携带 Last-Event-ID=%q，遵守服务端 retry=%v", attempt, lastID, wait)
	}

	var gotIDs []string
	var answerText strings.Builder

	err := client.Subscribe(context.Background(), srv.URL, func(ev Event) (bool, error) {
		gotIDs = append(gotIDs, ev.ID)
		if ev.Type == EventToken {
			var p LLMPayload
			_ = json.Unmarshal([]byte(ev.Data), &p)
			answerText.WriteString(p.Text)
		}
		return ev.Type == EventDone, nil
	})
	if err != nil {
		t.Fatalf("Subscribe with reconnect failed: %v", err)
	}

	// 验证恰好重连了 1 次，且服务端第二次收到了 Last-Event-ID: "3"
	reqs, lastIDs, _, _ := llm.Stats()
	if reqs != 2 || len(lastIDs) != 2 || lastIDs[0] != "" || lastIDs[1] != "3" {
		t.Fatalf("unexpected server stats: reqs=%d lastIDs=%v", reqs, lastIDs)
	}
	// 验证 1~8 全部连续收到，零丢失、零重复
	if strings.Join(gotIDs, ",") != "1,2,3,4,5,6,7,8" {
		t.Fatalf("expected contiguous IDs 1..8, got %v", gotIDs)
	}
	t.Logf("[断点续传成功] 总计收到 IDs=%v, 完整回答=%q", gotIDs, answerText.String())
}

// TestSSE_ClientCancelStopsServerGeneration 演示用户点击「停止生成」按钮的取消链路：
// 客户端在收到第 2 条事件后立刻调用 cancel()；
// Go http.Client 关闭底层连接 -> 服务端 r.Context().Done() 立刻触发 -> 停止后续推理，节省算力！
func TestSSE_ClientCancelStopsServerGeneration(t *testing.T) {
	llm := NewMockLLMServer(LLMServerConfig{
		TokenInterval: 30 * time.Millisecond,
	})
	srv := httptest.NewServer(llm)
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	client := NewClient(srv.Client())
	received := 0

	err := client.Subscribe(ctx, srv.URL, func(ev Event) (bool, error) {
		received++
		t.Logf("[客户端收到] id=%s type=%s", ev.ID, ev.Type)
		if received == 2 {
			t.Logf("[用户点击停止生成] 调用 cancel() 中断 SSE 流")
			cancel()
		}
		return false, nil
	})

	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}

	// 稍等几毫秒让服务端 goroutine 完成 ctx.Done() 清理
	deadline := time.Now().Add(300 * time.Millisecond)
	for time.Now().Before(deadline) {
		_, _, _, canceled := llm.Stats()
		if canceled >= 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}

	_, _, generated, canceled := llm.Stats()
	if canceled < 1 {
		t.Fatalf("expected server to detect cancellation via r.Context().Done(), got canceled=%d", canceled)
	}
	if generated >= 8 {
		t.Fatalf("expected server to stop early before generating all 8 events, got generated=%d", generated)
	}
	t.Logf("[服务端止损成功] 检测到取消次数=%d，总共只生成了 %d/8 条事件就立刻停机！", canceled, generated)
}

// TestSSE_HTTP204StopsReconnecting 演示 WHATWG §9.2 强制规范：
// 当服务端返回 HTTP 204 No Content 时，客户端必须永久停止，绝不能重连！
func TestSSE_HTTP204StopsReconnecting(t *testing.T) {
	llm := NewMockLLMServer(LLMServerConfig{Return204: true})
	srv := httptest.NewServer(llm)
	defer srv.Close()

	client := NewClient(srv.Client())
	err := client.Subscribe(context.Background(), srv.URL, func(ev Event) (bool, error) {
		t.Fatalf("should not receive any event on 204")
		return false, nil
	})

	if !errors.Is(err, ErrPermanentStop) {
		t.Fatalf("expected ErrPermanentStop on HTTP 204, got %v", err)
	}
	reqs, _, _, _ := llm.Stats()
	if reqs != 1 || client.ReconnectsDone != 0 {
		t.Fatalf("client MUST NOT reconnect on 204: reqs=%d reconnects=%d", reqs, client.ReconnectsDone)
	}
	t.Logf("[遵守 204 规范] 收到 204 No Content 后立刻永久停止，重连次数=%d", client.ReconnectsDone)
}

// TestSSE_WireFormatMultiLineAndLeadingSpace 验证 WHATWG §9.2.6 的两个经典细微规范：
// 1. 连续多行 data: 必须用 '\n' 拼接还原；
// 2. 冒号后只剥离「一个」前导空格（如果 LLM token 本身以空格开头如 " world"，第二个空格必须保留！）。
func TestSSE_WireFormatMultiLineAndLeadingSpace(t *testing.T) {
	rawStream := "" +
		": keepalive comment\n" +
		"id: 99\n" +
		"event: token\n" +
		"data:  hello\n" + // 注意冒号后有两个空格 -> 剥离第 1 个，保留 " hello"
		"data: world\n" +
		"\n"

	dec := NewDecoder(strings.NewReader(rawStream))
	ev, err := dec.Next()
	if err != nil {
		t.Fatalf("Next failed: %v", err)
	}
	if ev.ID != "99" || ev.Type != "token" || ev.Data != " hello\nworld" {
		t.Fatalf("unexpected decoded event: %+v", ev)
	}
	t.Logf("[线格式边界验证通过] id=%q type=%q data=%q", ev.ID, ev.Type, ev.Data)
}
