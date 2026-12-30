# RFC 6202 深度图解与 Go 实战：彻底搞懂 HTTP Long Polling 与 HTTP Streaming

> **为什么要先看懂 RFC 6202？**
> 当你打开 RFC 6455（WebSocket 协议）第 1.1 节时，第一段就会提到：**在 WebSocket 诞生之前，全世界的工程师都在用「双向 HTTP（Bidirectional HTTP）」——也就是 RFC 6202 总结的 `HTTP Long Polling`（长轮询）和 `HTTP Streaming`（流式传输）来硬凑实时通信**。
>
> 很多初学者初看这两个词容易发懵：它们听起来都是「HTTP 长连接」，到底有什么区别？电线上到底发了什么字节？为什么 RFC 6202 足足写了 25 页来吐槽它们的各种坑？
>
> 本文用**生活类比 + 真实 HTTP 原始报文 + 可运行的 Go 代码（含测试）**，把 RFC 6202 的全部核心内容（Section 1 ~ 6）一次讲透。

---

## 目录

1. [先看全景图：一张图 + 一个类比分清短轮询、长轮询与流式传输](#1-先看全景图一张图--一个类比分清短轮询长轮询与流式传输)
2. [核心术语速查表（阅读零突兀）](#2-核心术语速查表阅读零突兀)
3. [RFC 6202 Section 2：HTTP Long Polling（长轮询）全拆解](#3-rfc-6202-section-2http-long-polling长轮询全拆解)
4. [RFC 6202 Section 3：HTTP Streaming（流式传输）全拆解](#4-rfc-6202-section-3http-streaming流式传输全拆解)
5. [RFC 6202 Section 4 ~ 6：代表技术、HTTP 最佳实践与安全红线](#5-rfc-6202-section-4--6代表技术http-最佳实践与安全红线)
6. [代码文件地图与动手实操：跑通 Go 实验亲眼看现象](#6-代码文件地图与动手实操跑通-go-实验亲眼看现象)

---

## 1. 先看全景图：一张图 + 一个类比分清短轮询、长轮询与流式传输

### 1.1 形象类比：在餐厅等菜做好

假设你（客户端）在餐厅点了菜，想知道厨房（服务端）什么时候做好。但餐厅有一条死规矩（HTTP/1.1 协议）：**服务员不能主动来找你，只有你主动开口问，他才能回答你。**

| 方案 | 餐厅里的做法 | 本质特征 |
| :--- | :--- | :--- |
| **短轮询 (Short Polling)** | 你每 5 秒就站起来问一次：「菜好了吗？」服务员立刻答：「没好。」你坐下，5 秒后再问…… | **问完立刻答**，绝不等待；空转极严重。 |
| **HTTP Long Polling（长轮询）** | 你走过去问：「菜好了吗？」服务员**不立刻回答，直接把你晾在柜台前等着**；2 分钟后菜刚出锅，服务员立刻把菜递给你，**本次对话结束**。你端菜回桌，立刻再派下一个人去柜台继续「干等下一道菜」。 | **挂起请求等事件；送完一次就结束本次 HTTP 响应，客户端立刻发下一次 GET。** |
| **HTTP Streaming（流式传输）** | 你走到传菜口问一次：「把我的菜陆续给我。」服务员说：「好（`200 OK`）！」但**他永远不说「上菜完毕」**，而是每炒好一道菜就往传菜口推一盘（`Flush`），**同一场对话一直保持打开，永不挂断**！ | **只发一次 HTTP 请求，响应体永远不结束（Chunked），服务端源源不断往里吐数据块。** |

### 1.2 时间轴全景对比图

```text
【方式 A：HTTP Long Polling（长轮询）】—— 每次收完消息，必须发起新的 HTTP 请求
Client                         Server
  │── GET /poll?after=0 ────────►│
  │         (挂起等待...)         │ ◄── 有新消息 msg-1!
  │◄── 200 OK {msg-1} ──────────│ (本次 HTTP 响应彻底结束！)
  │   ▲                           │
  │   └── 空窗期 (Gap Window) ───►│ ◄── 此时若产生 msg-2，没连接可推，必须服务端暂存！
  │── GET /poll?after=1 ────────►│
  │◄── 200 OK {msg-2} ──────────│ (本次 HTTP 响应结束)
  │── GET /poll?after=2 ────────►│
  │         (挂起满 30s 超时)     │
  │◄── 200 OK {timed_out:true} ─│ (优雅超时，防止代理报 504)


【方式 B：HTTP Streaming（流式传输）】—— 全程只有「1 次」HTTP 请求，响应体永不关闭
Client                         Server
  │── GET /stream ──────────────►│
  │◄── 200 OK                    │
  │    Transfer-Encoding: chunked│ (响应头立刻发出，但响应体不关闭！)
  │                              │ ◄── 有新消息 chunk-1!
  │◄── f\r\ndata: chunk-1\n\n ──│ (立刻 Flush 推给客户端)
  │                              │ ◄── 有新消息 chunk-2!
  │◄── f\r\ndata: chunk-2\n\n ──│ (同一条 HTTP 响应继续推)
  │                              │ ◄── 有新消息 chunk-3!
  │◄── f\r\ndata: chunk-3\n\n ──│
  │◄── 0\r\n\r\n (直到流关闭) ───│
```

> **为什么这两种方式都要叫「Bidirectional HTTP（双向 HTTP）」？**
> 注意看上面的图：Long Polling 和 Streaming 解决的都是**「服务端 → 客户端」**的下行推送。如果客户端也要给服务端发消息（上行），**必须另开第二条独立的 HTTP POST 请求**！
> 也就是说，所谓的「双向 HTTP」本质上是用 **「1 条长期挂起的下行 GET 连接 + 1 条按需发送的上行 POST 连接」** 拼凑出来的双工假象！这也是 RFC 6455 吐槽它丑陋、最终发明单连接真全双工 WebSocket 的根本原因。

---

## 2. 核心术语速查表（阅读零突兀）

| 术语 / 字段 | 所属章节 | 一句话大白话解释 |
| :--- | :--- | :--- |
| **RFC 6202** | 全文 | 2011 年发布的 IETF 资料性文档（Informational），系统总结了 HTTP Long Polling 和 HTTP Streaming 的已知坑点与最佳实践。 |
| **Comet** | Section 1 | 2006 年前后流行起来的统称，指所有基于 HTTP 长连接实现「服务端推送」的技术（涵盖 Long Polling 和 Streaming）。 |
| **Gap Window（空窗期）** | Section 2.2 | 长轮询中，客户端收到上一次响应、到下一次 GET 请求抵达服务端之间的短暂空白时间；此时没有挂起的连接，服务端必须缓存消息防止丢失。 |
| **`Transfer-Encoding: chunked`** | Section 3.1 | HTTP/1.1 分块传输编码：服务端事先不知道响应体总长度（不发 `Content-Length`），而是把数据拆成一块块 `<十六进制长度>\r\n<数据>\r\n` 陆续发送，最后用 `0\r\n\r\n` 表示结束。 |
| **`http.Flusher`** | Go 标准库 | Go `net/http` 的接口：调用 `flusher.Flush()` 会把内存缓冲里的数据**立刻强行写进底层 TCP Socket**，而不是等缓冲区攒满或函数返回。 |
| **Proxy Buffering（代理缓冲）** | Section 3.2 & 5.3 | 中间代理（企业防火墙、安全网关、默认配置的 Nginx）会先攒齐整个 HTTP 响应体再转发，这是 **HTTP Streaming 的头号杀手**。 |
| **HTTP Pipelining（管线化）** | Section 5.2 | 在同一条 TCP 连接上不等上一个 HTTP 响应回来就连续发多个请求；但 HTTP/1.1 要求服务端**严格按请求到达顺序**返回响应，RFC 6202 明确警告**不要在长轮询上用它**。 |
| **HOL Blocking（队头阻塞）** | Section 5.2 | Head-of-Line Blocking：队首的请求迟迟不返回（例如挂起 30 秒的 `GET /poll`），导致排在后面的所有请求明明服务端已经处理完，却只能干等着它先结束才能往回传。 |
| **Bayeux / BOSH / SSE** | Section 4 | RFC 6202 点名介绍的三种经典双向/流式 HTTP 协议：Bayeux（CometD 用）、BOSH（XMPP 聊天用）、SSE（W3C 浏览器原生标准，至今广泛用于大模型流式输出）。 |

---

## 3. RFC 6202 Section 2：HTTP Long Polling（长轮询）全拆解

### 3.1 真实 HTTP 原始报文长什么样？

客户端发起一次带序号游标 `after=0` 的普通 HTTP/1.1 GET 请求：
```http
GET /poll?after=0 HTTP/1.1\r\n
Host: 127.0.0.1:8080\r\n
Connection: keep-alive\r\n
\r\n
```

服务端**先不回任何字节**，把这条请求挂在内存里（见 [long_polling.go](long_polling.go) 中的 `select`）。60 毫秒后有新消息产生，服务端立刻回传一个**完全标准的、带完整结束边界的 HTTP 200 响应**：
```http
HTTP/1.1 200 OK\r\n
Content-Type: application/json\r\n
Cache-Control: no-cache, no-store, must-revalidate\r\n
Content-Length: 82\r\n
\r\n
{"messages":[{"seq":1,"payload":"stock: AAPL = 210.5","sent_at":"..."}],"timed_out":false}
```
响应结束！客户端解析 JSON，更新本地游标 `after=1`，**立刻再发下一条 `GET /poll?after=1`**。

### 3.2 RFC 6202 Section 2.2 总结的 6 大痛点（对照我们的 Go 代码看解法）

| RFC 6202 指出的痛点 | 为什么会发生？ | 工程缓解方案（已在 `long_polling.go` 演示） |
| :--- | :--- | :--- |
| **1. 头部开销大（Header Overhead）** | 每推送一次事件就是一次完整的 HTTP 请求 + 响应，每次都要重复传 Cookie、User-Agent 等几百上千字节的 Header。 | 无法根治（HTTP 基因限制）；高频场景只能靠服务端**批量合并多条消息**在一次响应里返回。 |
| **2. 空窗期丢消息与乱序（Maximal Latency / Gap Window）** | 客户端收完 `msg-1` 还没发出下一次 GET 时，`msg-2`、`msg-3` 产生了。 | **必须给每条消息编单调递增 `Seq` 并在服务端维护队列**；客户端带 `?after=lastSeq` 来拉，服务端发现队列有货立刻批量返回！ |
| **3. 连接建立与频繁重建开销** | 若没复用 `Keep-Alive` TCP 连接，每次轮询都要重新 TCP + TLS 握手。 | 必须开启 HTTP/1.1 `Connection: keep-alive` 连接复用。 |
| **4. 超时与中间代理强杀（Timeouts）** | 挂起时间太长（如 5 分钟），中间 Nginx/防火墙会直接掐断并返回 `504 Gateway Timeout`。 | **优雅超时（Section 5.5）**：服务端主动设一个比代理更短的挂起超时（如 30~60 秒），到期主动返回空响应 `{timed_out: true}` 让客户端无痛重连。 |
| **5. 服务端海量挂起状态（Allocated Resources）** | 10 万用户在线 = 服务端同时挂起 10 万个未完成的 HTTP 请求上下文。 | 必须监听 `r.Context().Done()`，客户端一断开立刻清理 `waiters` 防止 goroutine 和内存泄漏。 |
| **6. 缓存污染（Caching）** | 某些老旧代理可能会缓存 `GET /poll?after=0` 的旧响应。 | 必须返回 `Cache-Control: no-cache, no-store, must-revalidate`。 |

---

## 4. RFC 6202 Section 3：HTTP Streaming（流式传输）全拆解

### 4.1 真实 HTTP 原始报文（看懂 `Transfer-Encoding: chunked`！）

为了消灭 Long Polling「每条消息都要重建一次 HTTP 请求」的开销，RFC 6202 Section 3 引入了 **HTTP Streaming**：客户端只发 **1 次** `GET /stream`，服务端**故意不发 `Content-Length`**，而是启用 HTTP/1.1 的 **Chunked 编码**，源源不断地往同一个响应体里写数据块：

```http
HTTP/1.1 200 OK\r\n
Content-Type: text/event-stream; charset=utf-8\r\n
Cache-Control: no-cache\r\n
X-Accel-Buffering: no\r\n
Transfer-Encoding: chunked\r\n
\r\n
f\r\n                    <-- 第 1 块：十六进制 0xf = 15 字节
data: chunk-1\n\n\r\n    <-- 15 字节真实载荷（调用 flusher.Flush() 立刻发出！）
f\r\n                    <-- 50ms 后第 2 块：同样 15 字节
data: chunk-2\n\n\r\n
f\r\n                    <-- 再过 50ms 第 3 块
data: chunk-3\n\n\r\n
0\r\n                    <-- 直到服务端关闭流，才发长度为 0 的终止块
\r\n
```

> **为什么代码里没看到 `f\r\n` 和 `0\r\n\r\n`？**
> 你翻开 [streaming.go](streaming.go) 会发现代码里只写了 `fmt.Fprintf(w, "data: %s\n\n", msg)` 和 `flusher.Flush()`，并没有手写 `f\r\n`；客户端 `ReadStreamClient` 里也没做解析 `f\r\n` 的逻辑。
>
> 这是因为 **Chunked 帧头/帧尾是由 Go 标准库 `net/http` 在底层 TCP 线上自动加/脱的**：
> - **服务端发送时**：只要你**不设置 `Content-Length`**，Go 的 `net/http` 在你调用 `flusher.Flush()` 时，会自动算出这段数据的长度（`"data: chunk-1\n\n"` 正好 15 字节 = `0xf`），然后在前面包上 `f\r\n`、后面包上 `\r\n` 发到网线上；等 `ServeHTTP` 函数返回时，它再自动补发终止块 `0\r\n\r\n`。
> - **客户端接收时**：Go 的 `http.Client` 在把数据交给 `resp.Body` 之前，会自动把 `f\r\n` 和 `\r\n` 剥掉，所以 `bufio.Scanner` 读到的只是干净的 `data: chunk-1\n\n`。
> - 如果你想亲眼看到线上的原始字节 `f\r\n`，不能用 `http.Client` 读，而是要用 `net.Dial` 直接读 TCP 字节流（或使用 `curl --raw` / Wireshark 抓包）。

> **核心顿悟：为什么 Go 代码里一定要写 `flusher.Flush()`？**
> Go 的 `net/http` 默认会在内存里攒满约 4KB 数据才发一次系统调用写进 TCP Socket。如果不调 `flusher.Flush()`，你 `fmt.Fprintf(w, "data: chunk-1\n\n")` 写了 15 字节后，它只会静静躺在服务器内存里，客户端永远收不到！

### 4.2 服务端代码怎么运作？—— 多客户端「连上即收」的广播模型

[streaming.go](streaming.go) 里的 `StreamingBroker` 模拟的是一个**实时广播大厅**：服务端通过 `clients map[chan string]struct{}` 维护所有**当前在线**的客户端。每个客户端连上来时间不同，收到的消息范围也不同：

```text
时间轴        t=0ms        t=30ms       t=80ms       t=130ms      t=180ms
服务端广播                  msg-1        msg-2        msg-3        CloseAll()
                            │            │            │            │
Client A   ── 连上(chA) ────┼── 收到 ────┼── 收到 ────┼── 收到 ────┼── 连接关闭
                            │            │            │            │
Client B                  (未连接) ─── 连上(chB) ── 收到 ────┼── 收到 ────┼── 连接关闭
                                                      ▲
                                             错过 msg-1（不补发！）
                                                                   │
Client C   ── 连上(chC) ────┼── 收到 ──── 主动断开(defer 清理 chC)
```

这里有三个很容易忽略的关键行为：
1. **每条连接各有一个专属通道 `ch`**：`ServeHTTP` 每次收到新的 `GET /stream`，都会单独 `make(chan string, 16)` 并登记进 `s.clients`；`Publish()` 会遍历当前所有在线客户端的 `ch` 逐一投递。
2. **「连上才收，断开即停，默认不补历史」**：`StreamingBroker` 没有保存历史消息队列——晚连上的 Client B 不会补收到连上之前的 `msg-1`，它只会从连上的那一刻开始持续收到后续消息（生产环境如 SSE 需要靠 `Last-Event-ID` + 历史缓存来实现断线补发）。
3. **与 `LongPollBroker` 的对比**：[long_polling.go](long_polling.go) 维护了带 `Seq` 序号的历史队列（专门用来扛「空窗期」），所以后发请求的客户端可以凭 `?after=lastSeq` 补齐之前错过的消息；而当前版本的 `StreamingBroker` 演示的是纯粹的**实时流式广播**。

### 4.3 RFC 6202 Section 3.2 总结的 4 大致命痛点

HTTP Streaming 看起来比 Long Polling 优雅得多，为什么当年没能一统天下，反而被 RFC 6202 重点警告？

1. **头号杀手：中间代理缓冲（Proxy Buffering）**
   - HTTP 规范允许中间代理（公司防火墙、杀毒网关、CDN、默认配置的反向代理）为了检查病毒或压缩，**先把整个 HTTP 响应体缓存完再转发**。
   - 对 Long Polling 而言这没关系（因为每次响应发完就结束了）；但对 HTTP Streaming 而言，响应体**永远不结束**，于是你的实时消息全被死死憋在代理内存里！我们在 [streaming.go](streaming.go) 里专门写了一个 `NewBufferingProxy` 让你亲眼复现这个惨案。
2. **没有内置消息边界（Message Framing）**
   - 浏览器或 TCP 协议栈可能把服务端两次 `Flush()` 合并成一个包，也可能把一次 `Flush()` 拆成两半。所以应用层必须自己定义分隔符（比如 `data: ...\n\n` 或 JSON Lines `\n`）。
3. **老旧客户端的内存无限增长**
   - 在早期浏览器（用 `XMLHttpRequest.responseText` 读流）里，流开得越久，`responseText` 字符串就越滚越大，开半小时浏览器直接 OOM 崩溃（现代的 `EventSource` / `ReadableStream` 才解决了这个问题）。
4. **依然是单向的**
   - 流式响应只能从「服务端 → 客户端」。客户端发数据还是得另走 HTTP POST，依然无法摆脱「两条连接」的窘境。

---

## 5. RFC 6202 Section 4 ~ 6：代表技术、HTTP 最佳实践与安全红线

### 5.1 Section 4：三种经典实现（了解生态定位）
- **4.1 Bayeux**：基于 JSON 的发布-订阅协议（CometD 框架采用），同时支持 Long Polling 和 Streaming 两种底层传输。
- **4.2 BOSH（Bidirectional-streams Over Synchronous HTTP）**：专门用来把 XMPP 即时通讯协议塞进两条同步 HTTP Long Polling 连接里，靠严格请求序号（`rid`）解决乱序和丢包。
- **4.3 Server-Sent Events（SSE）**：W3C 标准化的 **HTTP Streaming** 协议（`text/event-stream`），自带自动重连与 `Last-Event-ID` 断点续传。**今天 ChatGPT / Gemini 等大模型的流式打字机输出，底层用的正是它！**

### 5.2 Section 5：RFC 6202 写给所有工程师的 5 条 HTTP 最佳实践
1. **连接数限制（Section 5.1）**：HTTP/1.1 规范早期限制浏览器对同一域名最多只开 **2 条**（现代浏览器放宽到 **6 条**）并发 TCP 连接。双向 HTTP 的下行连接会长期占坑，标签页开多了会把整个网站卡死（详见下方 5.3 展开）。
2. **严禁对长轮询使用 HTTP Pipelining（Section 5.2）**：因为长轮询请求本身就要挂起几十秒，排在它后面的管线化请求会被全部堵死（详见下方 5.4 展开）。
3. **穿透代理规范（Section 5.3）**：强制关闭缓存（`Cache-Control: no-cache`），对流式响应尽量加 `X-Accel-Buffering: no`，并在必要时使用 **HTTPS（TLS）** 让透明 HTTP 代理无法拆包缓冲！
4. **超时策略（Section 5.5）**：长轮询超时建议设在 **30~120 秒** 之间，并且由服务端主动返回合法的空响应（不要靠断 TCP 触发超时）。
5. **优雅退避（Section 5.6）**：一旦发生网络错误或 5xx，客户端必须做**指数退避**再重连，绝不能 `while(true)` 疯狂死循环把代理和源站打成 DDoS。

### 5.3 展开：连接数限制（Section 5.1）是怎么把网页彻底卡死的？

> **为什么浏览器要限制同一域名的并发连接数？**
> 这是 HTTP/1.1 时代为了防止单个客户端同时开几十上百条 TCP 连接把服务器打爆而设的保护机制。早期规范（RFC 2616）建议同一域名最多 **2 条**并发连接；后来现代浏览器普遍放宽到 **6 条**。

问题在于：普通网页的请求都是**短平快**的（发完 50ms 就释放连接槽位），而 Long Polling / HTTP Streaming 的下行 `GET` 会**把 TCP 连接一直占着不放**。

#### 具体例子 1：早期浏览器（每域名最多 2 条连接）

假设你在公司内网打开了一个网页版客服系统 `chat.example.com`：

```text
chat.example.com 的并发连接槽位（上限 = 2）
┌──────────────────────────────────────────────┐
│ 槽位 1: GET /poll   [长期挂起 30s，等待客服消息] │  <-- 被标签页 1 永久占死
│ 槽位 2: GET /poll   [长期挂起 30s，等待客服消息] │  <-- 被标签页 2 永久占死
└──────────────────────────────────────────────┘
此时你在任意标签页点击「发送消息」或刷新头像：
  ⏳ POST /api/send      → 无空闲槽位，排队 Pending...
  ⏳ GET  /api/profile   → 无空闲槽位，排队 Pending...
  ⏳ GET  /avatar.png    → 无空闲槽位，排队 Pending...
```

只要你同时开了 **2 个标签页**，这个网站连一个按钮都点不动、一张图片都加载不出来——因为两个槽位全被挂起的长轮询占满了！哪怕只开 1 个标签页，如果此时正在上传一个大文件（占槽位 2），页面上其他所有 API 请求也得排队干等。

#### 具体例子 2：现代浏览器（每域名最多 6 条连接）

假设你打开了某个实时看板 / 股票行情 / 大模型对话网站 `app.example.com`，页面上用 **HTTP Streaming（SSE）** 持续接收推送：

```text
app.example.com 的并发连接槽位（上限 = 6）
┌────────────────────────────────────────────────┐
│ 槽位 1: Tab 1 的 GET /stream  [永不关闭]         │
│ 槽位 2: Tab 2 的 GET /stream  [永不关闭]         │
│ 槽位 3: Tab 3 的 GET /stream  [永不关闭]         │
│ 槽位 4: Tab 4 的 GET /stream  [永不关闭]         │
│ 槽位 5: Tab 5 的 GET /stream  [永不关闭]         │
│ 槽位 6: Tab 6 的 GET /stream  [永不关闭]         │
└────────────────────────────────────────────────┘
此时你新开 Tab 7 访问 app.example.com：
  ⏳ GET /index.html    → 在 Chrome DevTools 里永远显示「Pending / Stalled」！
  （整个标签页白屏转圈，直到你关掉前面 6 个标签页中的任意 1 个，才会瞬间加载出来！）
```

> **怎么解决？（从权宜之计到终极方案）**
> 1. **域名分片（Domain Sharding）**：把推送接口拆到独立子域名（如 `stream-1.example.com`、`stream-2.example.com`），绕开「同域名」计数限制；代价是 DNS、TLS 握手和运维成本都变高了。
> 2. **多标签页共享连接**：用浏览器的 `SharedWorker` 或 `BroadcastChannel`，让 6 个标签页只共享 **1 条**长连接，由主标签页把消息广播给其他标签页。
> 3. **协议升级（根本解法）**：
>    - 对「服务端 → 客户端」推送（如 SSE）：升级到 **HTTP/2**，同一域名下通常只需要 **1 条 TCP 连接**，通过多路复用（Multiplexing）可以同时跑上百条并发流，彻底告别 6 连接上限。
>    - 对「双向实时通信」：升级到 **WebSocket（RFC 6455）**，只需 1 条真正的全双工连接即可同时收发数据。

### 5.4 展开：HTTP Pipelining（Section 5.2）与队头阻塞

> **生活类比：点餐窗口怎么取餐？**
> - **普通 HTTP/1.1 Keep-Alive（无管线化）**：你点第 1 杯咖啡，**原地干等到咖啡做好拿在手里**，才开口点第 2 杯。
> - **HTTP Pipelining（管线化）**：你站在窗口前一口气连喊 3 句：「来杯冰美式！再来份薯条！再拿包纸巾！」（**不等上一个回复，就把多个请求连续发进同一条 TCP 连接**）。
> - **致命规则**：这个窗口没有叫号牌（**HTTP/1.1 报文里没有请求 ID**），所以店员**必须严格按照你喊单的顺序往外递东西**——先递咖啡、再递薯条、最后递纸巾。

#### 对比图：正常短请求 vs 混入 Long Polling 时的惨案

```text
【场景 A：普通短请求开启 Pipelining（理想情况）】
Client                         Server
  │── Req1: GET /a.js ─────────►│ (立刻处理，耗时 10ms)
  │── Req2: GET /b.css ────────►│ (立刻处理，耗时 10ms)
  │── Req3: GET /c.png ────────►│ (立刻处理，耗时 10ms)
  │◄─ Resp1: 200 OK (/a.js) ────│
  │◄─ Resp2: 200 OK (/b.css) ───│ (省去了来回等待网络往返 RTT 的时间)
  │◄─ Resp3: 200 OK (/c.png) ───│


【场景 B：Long Polling + HTTP Pipelining（RFC 6202 严厉警告的灾难现场）】
Client                         Server
  │── Req1: GET /poll?after=0 ─►│ (长轮询！挂起等待新消息，需要 30s)
  │── Req2: GET /api/user ─────►│ (1ms 就查完数据库了！但不能先发！)
  │── Req3: GET /style.css ────►│ (1ms 就读完磁盘了！但也不能先发！)
  │                             │
  │   ◄── 队头阻塞（HOL Blocking）──►
  │   因为 HTTP/1.1 没有请求 ID，服务端必须等 Req1 的响应先写完，
  │   才能把已经准备好的 Req2 和 Req3 写进同一个 TCP 连接！
  │                             │
  │   ...... 白白卡死 30 秒 ......
  │                             │
  │◄─ Resp1: 200 OK (poll 超时) ─│ (30s 后 Req1 终于返回)
  │◄─ Resp2: 200 OK (/api/user) ─│ (迟到了 29.999s 才发出来！)
  │◄─ Resp3: 200 OK (/style.css)─│ (迟到了 29.999s 才发出来！)
```

除了 Long Polling 会引发极端的**队头阻塞（HOL Blocking）**之外，HTTP Pipelining 在工程上还有两个天然硬伤：
1. **非幂等请求不能随便管线化**：如果连接中途断开，客户端不知道服务端到底执行了哪几个请求；像 `GET` 这种**幂等（重复执行结果一样）**的请求可以重试，但 `POST /pay` 这种修改状态的请求一旦重发就可能重复扣款。
2. **老旧代理和服务器兼容极差**：很多早期代理服务器压根没按顺序转发响应，甚至直接把管线化请求拼错、串号。

> **现状冷知识**：正因为上述坑太多，Chrome、Firefox、Safari 等现代浏览器**默认全部禁用了 HTTP/1.1 Pipelining**。真正实现「同一条连接上并发发请求、且谁先算完谁先回（不互相堵）」的技术，是后来的 **HTTP/2 多路复用**——它给每个请求打上了二进制的 `Stream ID`（相当于餐厅叫号牌），彻底消灭了 HTTP 应用层的队头阻塞。

### 5.5 Section 6：安全考量
- 必须防备「单用户恶意开几百条挂起的长轮询连接」耗尽服务端线程/文件描述符（DoS 攻击），需要限制单 IP / 单会话的并发挂起数。
- 必须防范浏览器自动带 Cookie 导致的跨站请求伪造（CSRF / 校验 `Origin`）。

---

## 6. 代码文件地图与动手实操：跑通 Go 实验亲眼看现象

### 6.1 本目录文件地图

| 文件 | 角色与职责 | 对应 RFC 6202 章节 |
| :--- | :--- | :--- |
| [long_polling.go](long_polling.go) | 完整可运行的 `LongPollBroker`（带 `Seq` 队列、空窗期批量补齐、优雅超时与 `Context` 取消清理）+ 客户端 `PollOnce` | Section 2.1, 2.2, 5.5 |
| [streaming.go](streaming.go) | 完整可运行的 `StreamingBroker`（Chunked + `http.Flusher` + `data: ...\n\n` 定界）+ 客户端 `ReadStreamClient` + **带缓冲代理模拟器 `NewBufferingProxy`** | Section 3.1, 3.2, 5.3 |
| [rfc6202_test.go](rfc6202_test.go) | 4 个纯本地闭环自动化实验，无需外网与第三方依赖，带 `-race` 竞态检测 | 全文验收实验 |

### 6.2 四段式动手实操

- **① 我们在做什么**：运行 [rfc6202_test.go](rfc6202_test.go) 中的 4 个纯本地测试，把前面讲的 4 个核心现象逐一跑出来看：
  1. `TestLongPolling_RealTimePushAndTimeout`：长轮询「有消息立刻唤醒」与「没消息优雅超时」；
  2. `TestLongPolling_GapWindowNoMessageLoss`：长轮询在「空窗期」靠 `Seq` 队列不丢消息；
  3. `TestHTTPStreaming_DirectFlushedChunks`：直连 HTTP Streaming 推一条立刻到一条；
  4. `TestHTTPStreaming_BufferingProxyPitfall`：同一套 HTTP Streaming 经过缓冲代理后被死死憋住。
- **② 为什么这么做**：这两个方案虽然早已是 WebSocket 诞生前的历史过渡，但光看文字很难体会「空窗期」和「代理缓冲」到底长什么样。用纯本地 Go 测试直接打出毫秒级时间戳，一眼就能看清问题本质，理解为什么后来必须发明 WebSocket。
- **③ 怎么操作**：在仓库根目录执行：

```bash
go test -race -v ./websocket/prereq/rfc6202/...
```

- **④ 你应该看到什么 & 逐个实验拆解**：

```text
=== RUN   TestLongPolling_RealTimePushAndTimeout
    rfc6202_test.go:36: [Long Polling 实时到达] 耗时=62ms, 收到消息: seq=1 payload="stock: AAPL = 210.5"
    rfc6202_test.go:50: [Long Polling 优雅超时] 耗时=151ms, timed_out=true (避免代理报 504)
--- PASS: TestLongPolling_RealTimePushAndTimeout (0.24s)
=== RUN   TestLongPolling_GapWindowNoMessageLoss
    rfc6202_test.go:86: [Long Polling 空窗期批量补齐] 立刻返回(耗时=1ms), 一次取回 2 条消息: "msg-2 (during gap)", "msg-3 (during gap)"
--- PASS: TestLongPolling_GapWindowNoMessageLoss (0.00s)
=== RUN   TestHTTPStreaming_DirectFlushedChunks
    rfc6202_test.go:122: [HTTP Streaming 直连实时到达] event="chunk-1", 端到端延迟=0s
    rfc6202_test.go:122: [HTTP Streaming 直连实时到达] event="chunk-2", 端到端延迟=0s
    rfc6202_test.go:122: [HTTP Streaming 直连实时到达] event="chunk-3", 端到端延迟=0s
--- PASS: TestHTTPStreaming_DirectFlushedChunks (0.19s)
=== RUN   TestHTTPStreaming_BufferingProxyPitfall
    rfc6202_test.go:163: [HTTP Streaming 遭遇缓冲代理] event-1 被延迟了 162ms 才收到！全部 3 条几乎在同一瞬间到达(时间跨度=0s)
--- PASS: TestHTTPStreaming_BufferingProxyPitfall (0.19s)
PASS
```

**逐个实验怎么看懂输出**：

| 实验 | 重点看哪一列 | 说明了什么 |
| :--- | :--- | :--- |
| **1. `RealTimePushAndTimeout`** | `耗时=62ms` vs `耗时=151ms, timed_out=true` | 测试代码在 60ms 时发布消息，第 62ms 客户端就收到了（挂起期间一旦有货立刻返回）；第 2 次请求没人发消息，等满设定的 150ms 超时后服务端主动回 `timed_out=true`，而不是干等代理掐断报 `504`。 |
| **2. `GapWindowNoMessageLoss`** | `耗时=1ms` + `一次取回 2 条消息` | 两次 GET 之间没有任何挂起连接，期间连续产生 `msg-2`、`msg-3`；客户端带 `?after=1` 再来拉时，服务端发现 `Seq` 队列里有未读消息，**不挂起、1ms 内立刻批量吐回**，一条没丢。 |
| **3. `DirectFlushedChunks`** | 3 行 `端到端延迟=0s` | 服务端每隔 50ms 广播一条并 `Flush()`，客户端在**同一条未关闭的 GET 响应里**立刻逐条收到了（本机回环延迟不到 0.5ms，四舍五入显示 `0s`）。注意：这里看不到线上的 `f\r\n`，是因为 `http.Client` 已经自动剥掉了 chunked 帧头。 |
| **4. `BufferingProxyPitfall`** | `event-1 被延迟了 162ms` + `时间跨度=0s` | 完全相同的 `StreamingBroker`，只是中间多了一层 `NewBufferingProxy`（模拟先 `io.ReadAll` 攒齐响应再转发）。最早发出的 `event-1` 被死死憋了 **162ms**，直到上游 `CloseAll()` 关闭流，3 条事件才在同一瞬间（跨度 `0s`）全吐出来——实时性彻底归零。 |

> **这组测试没覆盖什么（如实说明）**：
> - `StreamingBroker` 代码支持多客户端不同时间连入（第 4.2 节），但 `rfc6202_test.go` 当前只启动了 **1 个**客户端，没有单独写多客户端错峰连入的测试。
> - 客户端走的是 `http.Client`，所以输出里看不到 TCP 线上的原始 `f\r\n` 和 `0\r\n\r\n` 分块字节。
