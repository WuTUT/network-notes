package sse

import (
	"fmt"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"
	"time"
)

// LLMServerConfig 控制模拟 LLM SSE 服务端的行为（方便在测试中演示断线重连、取消与 204 终止）。
type LLMServerConfig struct {
	TokenInterval time.Duration // 每条事件之间的模拟生成耗时
	RetryMillis   int           // 通过 SSE retry: 字段下发给客户端的重连等待时间（毫秒）

	// DropAfterEventID > 0 时，服务端在第一次请求发完指定 ID 的事件后，
	// 主动强行断开底层连接（模拟公网抖动/代理超时断链），用于验证客户端携带 Last-Event-ID 断点续传！
	DropAfterEventID int

	// Return204 为 true 时直接返回 HTTP 204 No Content，用于验证客户端按 WHATWG §9.2 停止重连。
	Return204 bool
}

// MockLLMServer 模拟一个支持 SSE 流式输出（思考 -> 工具调用 -> 工具返回 -> Token 生成 -> 结束）的大模型服务端。
type MockLLMServer struct {
	cfg    LLMServerConfig
	script []Event // 预设的一整轮 LLM 生成事件序列（带单调递增 ID，支持断点续传）

	mu               sync.Mutex
	requestsSeen     int
	lastEventIDsSeen []string
	generatedCount   atomic.Int64 // 统计服务端实际生成了多少条事件（用于验证客户端取消后是否立刻止损）
	canceledCount    atomic.Int64 // 统计服务端通过 r.Context().Done() 感知到客户端取消的次数
	droppedOnce      atomic.Bool
}

// NewMockLLMServer 构建模拟 LLM SSE 服务端。
func NewMockLLMServer(cfg LLMServerConfig) *MockLLMServer {
	if cfg.TokenInterval == 0 {
		cfg.TokenInterval = 25 * time.Millisecond
	}
	if cfg.RetryMillis == 0 {
		cfg.RetryMillis = 50
	}

	// 构造一条完整的现代 Agent / LLM 回复链路：
	// 思考(thinking) -> 调工具(tool_call) -> 工具返回(tool_result) -> 逐 Token 输出(token) -> 结束(done)
	script := []Event{
		{ID: "1", Type: EventThinking, Data: LLMPayload{Text: "用户问北京天气，我需要先调用天气查询工具。"}.MustJSON()},
		{ID: "2", Type: EventToolCall, Data: LLMPayload{ToolName: "get_weather", ToolArgs: `{"city":"Beijing"}`}.MustJSON()},
		{ID: "3", Type: EventToolResult, Data: LLMPayload{ToolName: "get_weather", ToolOut: `{"temp_c":22,"cond":"晴"}`}.MustJSON()},
		{ID: "4", Type: EventThinking, Data: LLMPayload{Text: "已拿到温度 22°C、晴天，现在组织最终回答。"}.MustJSON()},
		{ID: "5", Type: EventToken, Data: LLMPayload{Text: "北京今天"}.MustJSON()},
		{ID: "6", Type: EventToken, Data: LLMPayload{Text: "天气晴朗，"}.MustJSON()},
		// 故意演示包含换行符的多行 data:，验证编解码器能否无损还原换行！
		{ID: "7", Type: EventToken, Data: LLMPayload{Text: "气温 22°C。\n适合出门散步！"}.MustJSON()},
		{ID: "8", Type: EventDone, Data: LLMPayload{StopCause: "stop"}.MustJSON()},
	}

	return &MockLLMServer{
		cfg:    cfg,
		script: script,
	}
}

// Stats 返回服务端观测到的请求统计，供测试断言。
func (s *MockLLMServer) Stats() (reqs int, lastIDs []string, generated int64, canceled int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	copied := make([]string, len(s.lastEventIDsSeen))
	copy(copied, s.lastEventIDsSeen)
	return s.requestsSeen, copied, s.generatedCount.Load(), s.canceledCount.Load()
}

// ServeHTTP 实现标准 SSE 响应流：
//  1. 读取客户端重连时自动附带的 Last-Event-ID 头，精准定位续传起点；
//  2. 设置 text/event-stream 与禁用缓冲响应头，不设 Content-Length（自动 Chunked）；
//  3. 每发一条事件立刻 flusher.Flush()；
//  4. 持续监听 r.Context().Done()，一旦客户端取消/断连，立刻停止模拟推理并释放资源！
func (s *MockLLMServer) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	lastEventID := r.Header.Get("Last-Event-ID")
	s.mu.Lock()
	s.requestsSeen++
	s.lastEventIDsSeen = append(s.lastEventIDsSeen, lastEventID)
	s.mu.Unlock()

	// WHATWG §9.2：返回 204 No Content 表示服务端永久终止流，客户端收到后 MUST NOT 重连！
	if s.cfg.Return204 {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}

	// 计算断点续传起始下标：跳过所有 <= lastEventID 的历史事件，实现零丢失、零重复！
	startIdx := 0
	if lastEventID != "" {
		if n, err := strconv.Atoi(lastEventID); err == nil && n >= 0 {
			startIdx = n
		}
	}

	// 标准 SSE 响应头
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no") // 告诉 Nginx 不要缓冲 SSE 流
	w.WriteHeader(http.StatusOK)

	// 先发一条保活注释（客户端应自动忽略）
	_ = WriteComment(w, fmt.Sprintf("stream-open resume_from=%d", startIdx))
	flusher.Flush()

	for i := startIdx; i < len(s.script); i++ {
		// 模拟大模型推理/工具执行耗时；同时监听客户端取消信号！
		timer := time.NewTimer(s.cfg.TokenInterval)
		select {
		case <-r.Context().Done():
			timer.Stop()
			// 客户端已取消或断开连接：立刻中止 LLM 推理，不再白白消耗算力！
			s.canceledCount.Add(1)
			return
		case <-timer.C:
		}

		ev := s.script[i]
		if i == startIdx {
			// 在首条事件附带 retry: 字段，动态告知客户端断线后的重连等待时间（毫秒）
			ev.Retry = s.cfg.RetryMillis
		}

		if err := WriteEvent(w, ev); err != nil {
			s.canceledCount.Add(1)
			return
		}
		flusher.Flush()
		s.generatedCount.Add(1)

		// 可选故障注入：发完指定 ID 后强行掐断本次 HTTP 流（未发 done 事件），
		// 用来在测试中验证客户端自动等待 retry 毫秒后携带 Last-Event-ID 重连！
		if s.cfg.DropAfterEventID > 0 && ev.ID == strconv.Itoa(s.cfg.DropAfterEventID) {
			if s.droppedOnce.CompareAndSwap(false, true) {
				// 直接返回结束响应体（客户端会读到意外 EOF 而非 EventDone，从而触发重连）
				return
			}
		}
	}
}
