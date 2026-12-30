# SSE（Server-Sent Events）协议规范与 Go 大模型流式输出实战

> **先回答你最关心的问题：SSE 有没有对应的 IETF RFC？**
> **没有！** 很多人会去 IETF 搜 SSE 的 RFC 编号，但搜不到。原因是：
> - **IETF**（管 TCP、HTTP、WebSocket RFC 6455、RFC 6202）在 **RFC 6202 Section 4.3** 里只简短介绍了 SSE；
> - **SSE 的真正官方权威规范由 WHATWG 维护**，写在 **《HTML Living Standard》第 9.2 节（Server-Sent Events）**（早期版本曾由 W3C 发布为独立规范）：
>   - 官方规范地址：`https://html.spec.whatwg.org/multipage/server-sent-events.html`
>
> 如果说上一节 [rfc6202](../rfc6202/README.md) 里的 `HTTP Streaming` 是「野路子手搓流式传输」，那么 **SSE 就是把 HTTP Streaming 彻底标准化的终极形态**——这也是今天 ChatGPT、Claude、Gemini 等所有大模型流式输出（思考 / 调工具 / 逐 Token 打字机）几乎清一色采用 SSE 的原因。

---

## 目录

1. [全景图：从裸 HTTP Streaming 到标准化 SSE，到底补齐了哪 4 块拼图？](#1-全景图从裸-http-streaming-到标准化-sse到底补齐了哪-4-块拼图)
2. [SSE 协议字段与核心术语速查表（零突兀）](#2-sse-协议字段与核心术语速查表零突兀)
3. [真实报文全链路追踪：一次带「思考 + 调工具 + 断线续传」的 LLM 流式对话](#3-真实报文全链路追踪一次带思考--调工具--断线续传的-llm-流式对话)
4. [深度拆解：SSE 的「自动重连规范」与「取消生成机制」](#4-深度拆解sse-的自动重连规范与取消生成机制)
5. [代码文件地图与动手实操：跑通 Go 服务端 + 客户端全套实验](#5-代码文件地图与动手实操跑通-go-服务端--客户端全套实验)

---

## 1. 全景图：从裸 HTTP Streaming 到标准化 SSE，到底补齐了哪 4 块拼图？

在 [rfc6202](../rfc6202/README.md) 里我们看到，裸 `HTTP Streaming` 只是打开一条 `Transfer-Encoding: chunked` 响应流不停 `Flush()`，但它留下 4 个烂摊子，**WHATWG §9.2（SSE）恰好把这 4 个坑全填平了**：

| 裸 HTTP Streaming 的痛点 | SSE（WHATWG §9.2）的标准化解法 | 形象类比 |
| :--- | :--- | :--- |
| **1. 没有标准消息边界**（各家各写各的分隔符） | 规定统一文本协议 `text/event-stream`：以 `field: value\n` 组织字段，**空行（`\n\n`）作为唯一事件派发边界**，多行 `data:` 自动用 `\n` 拼接。 | 给无边界的散装水流装上了统一规格的「透明快递盒」。 |
| **2. 断线后全靠业务手写重连与去重** | 内置 **`id:` + `Last-Event-ID` 断点续传**与 **`retry:` 重连间隔**规范，并明确定义收到 **`204 No Content`** 时必须永久停止重连。 | 快递盒子上印了编号，断电恢复后直接喊「从 3 号之后继续发！」 |
| **3. 闲置时容易被代理掐断，发心跳又怕污染业务数据** | 规定以冒号 **`:`** 开头的行为**注释行**（如 `: keepalive\n\n`），解码器自动静默忽略，专门用来穿透代理保活。 | 快递传送带上偶尔放一个空泡沫块让机器别休眠，收件人自动无视。 |
| **4. 单条流里区分不了多种业务事件** | 内置 **`event:`** 字段，让一条 SSE 流里可以清晰混发 `thinking`（思考）、`tool_call`（调工具）、`tool_result`（工具结果）、`token`（回答）、`done`（结束）等多种事件！ | 快递盒上贴彩色分类标签：思考件、工具件、回答件一目了然。 |

---

## 2. SSE 协议字段与核心术语速查表（零突兀）

| 字段 / 术语 | 规范出处 | 精确规则与易踩坑细节 |
| :--- | :--- | :--- |
| **`Content-Type: text/event-stream`** | WHATWG §9.2.2 | 服务端必须返回的 MIME 类型（编码强制 UTF-8）；客户端校验失败应直接终止连接。 |
| **`event: <type>`** | WHATWG §9.2.6 | 本条事件的业务类型名（如 `thinking`、`tool_call`、`token`）。若省略，规范规定默认为 `"message"`。 |
| **`data: <payload>`** | WHATWG §9.2.6 | 事件载荷；**允许连续出现多行 `data:`**，解码器必须用 `\n` 拼接。冒号后若紧跟空格，**只剥离 1 个空格**（第 2 个空格起属于真实内容——这对 LLM Token 中的前导空格如 `" world"` 极其重要！）。 |
| **`id: <string>`** | WHATWG §9.2.6 | 更新客户端的 `LastEventID` 缓冲区（禁止含 `\x00` 字符）。若后续事件省略 `id:`，客户端会**保留旧值**不会清空。 |
| **`retry: <ms>`** | WHATWG §9.2.6 | 必须是纯 ASCII 非负整数（单位毫秒），用于服务端动态调整客户端的断线重连间隔。含非数字字符时必须忽略。 |
| **`: <comment>`** | WHATWG §9.2.6 | 注释行，客户端必须忽略；工程上广泛用于每 15~30 秒发一次保活心跳防止 Nginx/负载均衡超时掐断。 |
| **`Last-Event-ID`** | WHATWG §9.2.5 | 客户端自动重连时附带在 HTTP 请求头里的字段，值为断线前收到的最后一个 `id`。 |
| **HTTP `204 No Content`** | WHATWG §9.2.5 | 规范规定的「永久闭嘴信号」：服务端返回 204 时，客户端 **MUST NOT** 再重连。 |
| **`r.Context().Done()`** | Go `net/http` | 服务端感知客户端取消或断开 TCP 连接的核心通道；收到信号应立刻中止大模型推理止损。 |

---

## 3. 真实报文全链路追踪：一次带「思考 + 调工具 + 断线续传」的 LLM 流式对话

下面是一条完全真实的电线级 SSE 报文，展示了用户问「北京今天天气怎么样」时，大模型服务端与客户端之间到底发生了什么：

```http
【第 1 次连接】
Client -> Server:
GET /v1/chat/stream HTTP/1.1\r\n
Accept: text/event-stream\r\n
Cache-Control: no-cache\r\n
\r\n

Server -> Client (200 OK, Transfer-Encoding: chunked, 每条事件后立刻 Flush):
: stream-open resume_from=0\n\n

retry: 40\n
id: 1\n
event: thinking\n
data: {"text":"用户问北京天气，我需要先调用天气查询工具。"}\n\n

id: 2\n
event: tool_call\n
data: {"tool_name":"get_weather","tool_args":"{\"city\":\"Beijing\"}"}\n\n

id: 3\n
event: tool_result\n
data: {"tool_name":"get_weather","tool_out":"{\"temp_c\":22,\"cond\":\"晴\"}"}\n\n

    ⚡ [模拟网络抖动！此时还没收到 event: done，底层 TCP 突然断开了！]

【第 2 次连接（自动重连 + 断点续传）】
Client 等待 40ms（遵守服务端刚才下发的 retry: 40），然后自动发起新请求：
GET /v1/chat/stream HTTP/1.1\r\n
Accept: text/event-stream\r\n
Last-Event-ID: 3\r\n             <-- 核心！告诉服务端「我上次收到了 3 号，从 4 号接着发」
\r\n

Server -> Client (直接跳过 1~3，从 id=4 无缝续传！):
: stream-open resume_from=3\n\n

id: 4\n
event: thinking\n
data: {"text":"已拿到温度 22°C、晴天，现在组织最终回答。"}\n\n

id: 5\n
event: token\n
data: {"text":"北京今天"}\n\n
...
id: 8\n
event: done\n
data: {"stop_cause":"stop"}\n\n  <-- 业务层收到 done，客户端正常关闭，不再重连！
```

---

## 4. 深度拆解：SSE 的「自动重连规范」与「取消生成机制」

### 4.1 自动重连规范（WHATWG §9.2.5 Re-establishing the connection）

客户端在遇到流结束（EOF）或网络错误时，**不是无脑死循环重连**，而是严格遵循以下状态决策表：

| 发生的情况 | 规范要求（WHATWG §9.2） | 我们的 Go 客户端 (`client.go`) 怎么做 |
| :--- | :--- | :--- |
| 正常收到业务结束事件（如 `event: done`） | 客户端主动关闭流，不重连 | `onEvent` 返回 `stop=true` → 关闭 `resp.Body` 并返回 `nil` |
| 服务端返回 **`204 No Content`** | **永久停止，禁止重连** | 立刻返回 `ErrPermanentStop`，重连次数为 `0` |
| 服务端返回 **`4xx`** 或非法 `Content-Type` | 永久失败，不重连 | 直接返回错误，防止无效死循环轰炸服务端 |
| 服务端返回 `5xx` / 网络闪断 / 未收到 `done` 就遇到 `EOF` | 等待 `reconnection time`（由 `retry:` 更新，默认通常 3s）后，携带 **`Last-Event-ID`** 头重连 | 走 `waitReconnect(ctx, retryWait)`，下次 GET 自动附带 `Last-Event-ID` |
| 本地调用方取消 `ctx` | 立刻终止，不再重连 | `select` 立刻响应 `<-ctx.Done()` 返回 `context.Canceled` |

> **工程补充**：浏览器原生的 `new EventSource(url)` 只支持 `GET` 且不能自定义 `Authorization` 请求头，所以很多 LLM 前端会改用 `fetch()` + 手写 SSE 解析器（和我们这里的 Go `Client` 思路完全一致），在遵循 WHATWG 重连规范的基础上额外加上「指数退避 + 最大重试次数上限」。

### 4.2 取消生成规范（用户点了「停止生成」按钮，底层发生了什么？）

因为 SSE 是**服务端 → 客户端单向流**，客户端不能往同一条 SSE 响应流里「倒着写」一个 cancel 帧。业界处理取消有**两层标准机制**：

1. **传输层取消（主流、最直接，已在 `server.go` & `client.go` 完整实现）**：
   - 客户端调用 `cancel()` 取消绑定在 `http.Request` 上的 `context.Context`；
   - 客户端 HTTP 栈立刻关闭底层 TCP 连接（HTTP/1.1 发送 TCP `FIN/RST`，HTTP/2 发送单流 `RST_STREAM` 帧而不影响其他请求）；
   - 服务端的 `r.Context().Done()` **毫秒级触发**，推理循环立刻退出，**不再白白烧 GPU 生成后面的 Token**！
2. **应用层显式取消（进阶生产补充）**：
   - 如果客户端与源站之间隔着多层复杂代理，某些代理可能延迟几秒才把客户端断连传导给源站；或者你的 Agent 工具调用是在后台异步跑的，支持「断网不中断、重连继续看」。
   - 此时可以额外配一个 `POST /v1/runs/{run_id}/cancel` 控制接口，由服务端主动取消该 `run_id` 对应的后台 `context.CancelFunc`。

---

## 5. 代码文件地图与动手实操：跑通 Go 服务端 + 客户端全套实验

### 5.1 文件地图

| 文件 | 职责与核心亮点 |
| :--- | :--- |
| [protocol.go](protocol.go) | 严格遵循 WHATWG §9.2.6 的 `WriteEvent` / `WriteComment` / `Decoder`（支持多行 `data:`、单空格剥离、`id:` 保持、`retry:` 纯数字校验、`: comment` 忽略）及 LLM 业务事件结构 |
| [server.go](server.go) | `MockLLMServer`：完整模拟 `thinking → tool_call → tool_result → token → done` 流程；支持 `Last-Event-ID` 断点续传、`r.Context().Done()` 实时止损、故障注入断链、HTTP `204` 终止 |
| [client.go](client.go) | 规范级 Go SSE `Client`：自动重连 + `Last-Event-ID` + `retry:` 延迟 + `204/4xx` 停止 + `context.Context` 实时取消 |
| [sse_test.go](sse_test.go) | 5 个纯本地闭环实验（全生命周期、断线重连零丢零重、客户端取消服务端止损、HTTP 204 禁重连、线格式多行与前导空格边界） |

### 5.2 四段式动手实操

- **① 我们在做什么**：运行 `sse_test.go` 中的 5 个本地测试，完整观察 LLM 的思考/调工具/Token 流、半路断线自动续传、用户点取消后服务端立刻停机止损，以及 HTTP 204 停止重连规范。
- **② 为什么这么做**：把抽象的 WHATWG §9.2 文本规则变成肉眼可见的日志与竞态检测断言，同时为你以后写自己的 AI Agent 客户端/服务端打下可直接复用的代码底子。
- **③ 怎么操作**：在仓库根目录运行：

```bash
go test -race -v ./websocket/prereq/sse/...
```

- **④ 你应该看到什么 & 怎么看懂输出**：

```text
=== RUN   TestSSE_LLMFullLifecycle
    sse_test.go:36: [id=1][思考] 用户问北京天气，我需要先调用天气查询工具。
    sse_test.go:38: [id=2][调工具] get_weather({"city":"Beijing"})
    sse_test.go:40: [id=3][工具返回] get_weather => {"temp_c":22,"cond":"晴"}
    sse_test.go:36: [id=4][思考] 已拿到温度 22°C、晴天，现在组织最终回答。
    sse_test.go:42: [id=5][回答Token] "北京今天"
    sse_test.go:42: [id=6][回答Token] "天气晴朗，"
    sse_test.go:42: [id=7][回答Token] "气温 22°C。\n适合出门散步！"
    sse_test.go:45: [id=8][结束] stop_cause=stop
--- PASS: TestSSE_LLMFullLifecycle (0.11s)
=== RUN   TestSSE_AutoReconnectWithLastEventID
    sse_test.go:80: [自动重连触发] 第 1 次重连，携带 Last-Event-ID="3"，遵守服务端 retry=40ms
    sse_test.go:108: [断点续传成功] 总计收到 IDs=[1 2 3 4 5 6 7 8], 完整回答="北京今天天气晴朗，气温 22°C。\n适合出门散步！"
--- PASS: TestSSE_AutoReconnectWithLastEventID (0.13s)
=== RUN   TestSSE_ClientCancelStopsServerGeneration
    sse_test.go:129: [客户端收到] id=1 type=thinking
    sse_test.go:129: [客户端收到] id=2 type=tool_call
    sse_test.go:131: [用户点击停止生成] 调用 cancel() 中断 SSE 流
    sse_test.go:158: [服务端止损成功] 检测到取消次数=1，总共只生成了 2/8 条事件就立刻停机！
--- PASS: TestSSE_ClientCancelStopsServerGeneration (0.07s)
=== RUN   TestSSE_HTTP204StopsReconnecting
    sse_test.go:181: [遵守 204 规范] 收到 204 No Content 后立刻永久停止，重连次数=0
--- PASS: TestSSE_HTTP204StopsReconnecting (0.00s)
=== RUN   TestSSE_WireFormatMultiLineAndLeadingSpace
    sse_test.go:205: [线格式边界验证通过] id="99" type="token" data=" hello\nworld"
--- PASS: TestSSE_WireFormatMultiLineAndLeadingSpace (0.00s)
PASS
```

> **下一步自然衔接**：
> 到这里，你已经亲手跑通了从 **HTTP Long Polling** → **HTTP Streaming** → **标准化 SSE（单向流式巅峰）** 的完整演进史。你会很自然地看到最后一块拼图：*「SSE 做单向流式推送已经这么香了，但当我的业务需要客户端也像打字机一样持续、低延迟地往服务端推流（比如实时语音通话、多人协同、代理隧道）时，该怎么办？」*——答案就是目录上一层的 [websocket_first_principles.md](../websocket_first_principles.md) 和 RFC 6455！
