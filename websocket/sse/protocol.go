package sse

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"strconv"
	"strings"
)

// Event 表示一条符合 WHATWG HTML Standard §9.2 (Server-Sent Events) 规范的 SSE 事件。
//
// SSE 协议线格式（每行以 \n 或 \r\n 结尾，空行表示「派发本条事件」）：
//
//	: 这是注释行（通常用于保活心跳，客户端必须忽略）
//	retry: 3000            <- 可选：服务端指示客户端断线重连的等待毫秒数
//	id: 42                 <- 可选：事件 ID，客户端记住它并在重连时通过 Last-Event-ID 头回传
//	event: tool_call       <- 可选：事件类型名（若省略，规范规定默认为 "message"）
//	data: {"name":"..."}   <- 事件载荷；允许出现多行 data:，客户端必须用 '\n' 拼接
//	                       <- 空行！触发事件派发
type Event struct {
	ID    string // id 字段（用于断点续传）
	Type  string // event 字段（默认为 "message"）
	Data  string // data 字段（多行 data 会用 "\n" 拼接）
	Retry int    // retry 字段（毫秒，> 0 时表示服务端下发了新的重连间隔）
}

// LLM 流式业务事件类型常量（模拟现代大模型如 Claude / OpenAI / Gemini 的流式输出协议）。
const (
	EventThinking   = "thinking"    // 模型内部推理/思考过程片段
	EventToolCall   = "tool_call"   // 模型请求调用外部工具（如查天气、查数据库）
	EventToolResult = "tool_result" // 工具执行完毕后回填的结果
	EventToken      = "token"       // 面向用户展示的最终回答 Token 片段
	EventDone       = "done"        // 本轮生成彻底结束（客户端收到后应正常停止，不再重连）
)

// LLMPayload 是各阶段事件 data 字段里的 JSON 结构。
type LLMPayload struct {
	Text      string `json:"text,omitempty"`
	ToolName  string `json:"tool_name,omitempty"`
	ToolArgs  string `json:"tool_args,omitempty"`
	ToolOut   string `json:"tool_out,omitempty"`
	StopCause string `json:"stop_cause,omitempty"`
}

// MustJSON 将 LLMPayload 序列化为 JSON 字符串（用于演示代码简化）。
func (p LLMPayload) MustJSON() string {
	b, err := json.Marshal(p)
	if err != nil {
		panic(err)
	}
	return string(b)
}

// WriteComment 按 SSE 规范写入一条注释行（以 ':' 开头），常用于穿透代理的保活心跳。
func WriteComment(w io.Writer, text string) error {
	_, err := fmt.Fprintf(w, ": %s\n\n", text)
	return err
}

// WriteEvent 按 WHATWG §9.2 规范将 Event 编码并写入输出流。
// 特别注意：如果 Data 中包含换行符 '\n'，必须拆分成多行 "data: ...\n"，
// 否则一个裸换行符会被客户端误认为字段结束甚至空行提前派发事件！
func WriteEvent(w io.Writer, ev Event) error {
	var buf bytes.Buffer
	if ev.Retry > 0 {
		fmt.Fprintf(&buf, "retry: %d\n", ev.Retry)
	}
	if ev.ID != "" {
		// WHATWG §9.2：id 字段不能包含 NULL 字符 (\x00) 或换行符
		cleanID := strings.NewReplacer("\r", "", "\n", "", "\x00", "").Replace(ev.ID)
		fmt.Fprintf(&buf, "id: %s\n", cleanID)
	}
	if ev.Type != "" && ev.Type != "message" {
		fmt.Fprintf(&buf, "event: %s\n", ev.Type)
	}
	if ev.Data != "" {
		for _, line := range strings.Split(ev.Data, "\n") {
			fmt.Fprintf(&buf, "data: %s\n", line)
		}
	}
	// 空行：正式触发客户端派发这条事件！
	buf.WriteByte('\n')
	_, err := w.Write(buf.Bytes())
	return err
}

// Decoder 实现严格遵循 WHATWG HTML Standard §9.2.6 (Interpreting an event stream) 的流式解码器。
type Decoder struct {
	scanner *bufio.Scanner

	// 规范要求客户端在单次连接内维护「最近一次收到的事件 ID」；
	// 注意：即使某条后续事件没有带 id 字段，lastEventID 仍保留旧值，不会被清空！
	LastEventID string
	// 服务端通过 retry: 下发的最新重连间隔（毫秒），0 表示服务端未指定。
	RetryMillis int
}

// NewDecoder 创建一个 SSE 流解码器。
func NewDecoder(r io.Reader) *Decoder {
	sc := bufio.NewScanner(r)
	// 允许单条事件最大 1MB（防止长 JSON 或多行思考文本撑破默认的 64KB 缓冲）
	sc.Buffer(make([]byte, 0, 4096), 1024*1024)
	return &Decoder{scanner: sc}
}

// Next 阻塞读取并返回下一条完整的 SSE 事件。
// 当底层 HTTP 流正常或异常结束时，返回 io.EOF（或具体读取错误）。
func (d *Decoder) Next() (Event, error) {
	var (
		eventType string
		dataLines []string
		hasData   bool
		retrySet  int
	)

	for d.scanner.Scan() {
		line := d.scanner.Text()
		// bufio.Scanner 默认已剥离末尾 \n 和 \r\n；兼容裸 \r 边界
		line = strings.TrimSuffix(line, "\r")

		// 1. 遇到空行：派发当前累积的事件（规范 §9.2.6 Dispatch the event）
		if line == "" {
			if !hasData {
				// 规范规定：若 data 缓冲区为空（例如前面只有注释行或仅含 retry），不派发事件，重置 eventType 继续读
				eventType = ""
				continue
			}
			if eventType == "" {
				eventType = "message" // 规范默认事件名
			}
			return Event{
				ID:    d.LastEventID,
				Type:  eventType,
				Data:  strings.Join(dataLines, "\n"),
				Retry: retrySet,
			}, nil
		}

		// 2. 以 ':' 开头的是注释行（如 ": heartbeat"），按规范直接忽略
		if strings.HasPrefix(line, ":") {
			continue
		}

		// 3. 按第一个 ':' 切分 field 和 value；若没有 ':'，整行都是 field，value 为空
		field, value, found := strings.Cut(line, ":")
		if found && strings.HasPrefix(value, " ") {
			// WHATWG §9.2.6：如果冒号后面紧跟一个空格 (U+0020)，只剥离这「一个」前导空格！
			// （如果有两个空格，第二个空格属于真实内容，必须保留，这对 LLM token 中的空格极其重要！）
			value = value[1:]
		}

		switch field {
		case "event":
			eventType = value
		case "data":
			dataLines = append(dataLines, value)
			hasData = true
		case "id":
			// WHATWG §9.2.6：包含 NULL 字符的 id 必须被忽略
			if !strings.ContainsRune(value, '\x00') {
				d.LastEventID = value
			}
		case "retry":
			// WHATWG §9.2.6：只有全部由 ASCII 数字组成的非负整数才有效，否则必须忽略
			if ms, err := strconv.Atoi(value); err == nil && ms >= 0 && isAllASCIIDigits(value) {
				d.RetryMillis = ms
				retrySet = ms
			}
		default:
			// 未知字段名按规范忽略
		}
	}

	if err := d.scanner.Err(); err != nil {
		return Event{}, err
	}
	return Event{}, io.EOF
}

func isAllASCIIDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}
