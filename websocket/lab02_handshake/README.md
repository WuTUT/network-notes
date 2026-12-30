# Lab 2：HTTP/1.1 Upgrade 握手引擎、安全防线与无损连接接管（Handshake & Hijack）

> **动手写代码前强烈建议先做 5 分钟实操**：阅读 [Lab 2 前置实操手册](./HANDSON.md)，亲手验算 RFC 6455 暗号并复现 `bufio.Reader` 预读吞字节惨案。  
> **与前序 Lab 的衔接**：在 [Lab 1（Binary Framing）](../lab01_framing/README.md) 中，你已经实现了能在任意字节流上严格收发 RFC 6455 帧的 `Framer`。本 Lab 负责把一条普通的 HTTP/1.1 TCP 连接安全地升级并无损移交给 `Framer`。

---

## 目录

1. [一、为什么需要握手引擎？Lab 1 留下的“安全与穿墙”缺口](#一为什么需要握手引擎lab-3-留下的安全与穿墙缺口)
2. [二、全景图与术语速查表（阅读零突兀）](#二全景图与术语速查表阅读零突兀)
3. [三、真实报文端到端追踪：从 HTTP `GET` 到 `101` 再到无缝接管](#三真实报文端到端追踪从-http-get-到-101-再到无缝接管)
4. [四、协议不变量与安全红线（RFC 6455 §4 & §10）](#四协议不变量与安全红线rfc-6455-4--10)
5. [五、文件地图与已提供代码的设计缘由](#五文件地图与已提供代码的设计缘由)
6. [六、接口契约、设计缘由与思考脚手架（无伪代码剧透）](#六接口契约设计缘由与思考脚手架无伪代码剧透)
7. [七、测试分层、验收命令与调试手册](#七测试分层验收命令与调试手册)
8. [八、工程权衡与主流生产库对照](#八工程权衡与主流生产库对照)
9. [九、深度思考题](#九深度思考题)

---

## 一、为什么需要握手引擎？Lab 1 留下的“安全与穿墙”缺口

在 Lab 1 中，只要两端都用 `lab01_framing.Framer` 绑在一条裸 TCP 连接上，就可以全双工收发帧了。但如果我们把裸 `Framer` 直接放到真实的互联网与浏览器环境里，立刻会撞上三堵墙：

1. **防火墙与七层代理拦路**：企业防火墙、Nginx、CDN 通常只放行 80/443 端口上符合 HTTP/1.1 规范的流量，裸 TCP 帧会被直接丢弃；
2. **跨协议攻击与协议确认**：浏览器绝不允许恶意网页直接向内网 Redis/SMTP 发任意字节，必须先通过一次标准的 HTTP/1.1 握手，由目标服务器通过 `Sec-WebSocket-Accept` 暗号**明确表态“我懂 RFC 6455 且同意升级”**；
3. **跨站 WebSocket 劫持（CSWSH）**：浏览器发起 `new WebSocket("wss://bank.example/ws")` 时，会自动附带用户在 `bank.example` 的登录 Cookie，**却不会受传统 CORS 同源策略的预检拦截**！如果服务端不严格检查 `Origin` 请求头，任何恶意网站都能冒充用户连上后台 WebSocket 偷取数据。

因此，RFC 6455 §4 设计了一套极其克制而精密的 **HTTP/1.1 Opening Handshake（开启握手）**——这就是本 Lab 要实现的双端引擎（服务端 `Upgrader` + 客户端 `Dialer`）。

---

## 二、全景图与术语速查表（阅读零突兀）

### 2.1 握手引擎的双端协作全景

> **形象类比：普通快递员进机密大楼办“永久通行证”**
> - **客户端 `Dialer`**：按大楼访客规范（HTTP/1.1 `GET`）填好申请表，附上一串随机暗号（`Sec-WebSocket-Key`）和期望使用的业务语言（`Sec-WebSocket-Protocol`）。
> - **服务端 `Upgrader`**：先核对访客是不是从自家门口来的（`Origin` 校验），再核对表格字段是否齐全、版本号是不是 `13`，无误后用固定密码本（`MagicGUID` + SHA-1）算出回执暗号盖章 `101`，最后**把前台登记窗口直接切换成内部专线（`Hijack`）**——并且把访客心急提前塞进门缝的包裹（`bufio.Reader` 预读字节）原封不动一起交给下一道工序！

```text
  Client (Dialer)                                   Server (Upgrader)
     │                                                     │
     │  1. 生成 16B 随机 Nonce -> Base64 编码为 Key          │
     │  2. 发送 HTTP/1.1 GET + Upgrade + Connection + Key  │
     ├────────────────────────────────────────────────────►│
     │                                                     │ 3. 逐项校验:
     │                                                     │    GET / HTTP>=1.1 / Origin(403)
     │                                                     │    Version==13(426) / Upgrade /
     │                                                     │    Connection / 16B Key(400)
     │                                                     │ 4. 协商 Subprotocol + 计算 Accept
     │                                                     │ 5. Hijack() 接管连接 & 写回 101
     │◄────────────────────────────────────────────────────┤
     │  6. 校验 101 / Upgrade / Connection / Accept / Proto │
     │  7. 包装预读缓冲为无损 net.Conn                       │ 7. 包装预读缓冲为无损 net.Conn
     ▼                                                     ▼
  [ Lab 1 Framer (RoleClient) ] ◄══ 全双工二进制帧 ══► [ Lab 1 Framer (RoleServer) ]
```

### 2.2 本节核心字段、状态码与术语速查表

| 术语 / HTTP 头 / 状态码 | 规范出处 | 一句话精准说明 |
| :--- | :--- | :--- |
| **`Upgrade: websocket`** | RFC 6455 §4.1 | 声明客户端期望将当前 HTTP/1.1 连接切换为 WebSocket 协议（token 大小写不敏感）。 |
| **`Connection: Upgrade`** | RFC 6455 §4.1 | 告诉沿途 HTTP 代理：`Upgrade` 是逐跳头（hop-by-hop）。**注意**：真实浏览器常发 `Connection: keep-alive, Upgrade` 多个逗号分隔 token。 |
| **`Sec-WebSocket-Key`** | RFC 6455 §4.1 | 客户端生成的 **16 字节随机值**经标准 Base64 编码后的 24 字符字符串（防代理缓存重放，也是协议理解度挑战）。 |
| **`Sec-WebSocket-Accept`** | RFC 6455 §4.2.2 | 服务端对 `Base64(SHA1(Sec-WebSocket-Key + MagicGUID))` 的计算结果，证明对端真实现了 RFC 6455。 |
| **`Sec-WebSocket-Version: 13`** | RFC 6455 §4.1 | 协议版本号；若客户端传非 `13`，服务端应返回 **`426 Upgrade Required`** 并在响应头附带 `Sec-WebSocket-Version: 13`。 |
| **`Sec-WebSocket-Protocol`** | RFC 6455 §4.1 | 应用层子协议协商头（如 `graphql-ws`、`echo.v1`）。客户端可传多个候选，服务端**最多只回一个**且必须在客户端候选列表内。 |
| **`Origin`** | RFC 6455 §10.2 | 浏览器自动附加的网页来源（如 `https://app.example.com`），脚本无法伪造；服务端据此拦截 **CSWSH** 跨站劫持。 |
| **`101 Switching Protocols`** | RFC 7231 / RFC 6455 | HTTP 协议切换成功状态码。空行 `\r\n\r\n` 后的第 1 个字节起，TCP 流正式进入 RFC 6455 二进制帧模式。 |
| **`http.Hijacker`** | Go `net/http` | Go HTTP 服务端接口：`Hijack()` 让业务代码接管底层 `net.Conn` 与 `net/http` 已创建的 `*bufio.ReadWriter`，脱离标准 HTTP 生命周期。 |

---

## 三、真实报文端到端追踪：从 HTTP `GET` 到 `101` 再到无缝接管

假设客户端调用 `Dialer{Subprotocols: []string{"json.v2", "echo.v1"}}.Dial(ctx, "ws://127.0.0.1:8080/ws")`，服务端配置了 `Upgrader{Subprotocols: []string{"chat.v1", "echo.v1"}}`：

```http
【1. 客户端 -> 服务端（明文 HTTP/1.1 请求）】
GET /ws HTTP/1.1\r\n
Host: 127.0.0.1:8080\r\n
Upgrade: websocket\r\n
Connection: Upgrade\r\n
Sec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n
Sec-WebSocket-Version: 13\r\n
Sec-WebSocket-Protocol: json.v2, echo.v1\r\n
\r\n

【2. 服务端 -> 客户端（101 协议切换响应，紧跟可选的抢跑帧）】
HTTP/1.1 101 Switching Protocols\r\n
Upgrade: websocket\r\n
Connection: Upgrade\r\n
Sec-WebSocket-Accept: s3pPLMBiTxaQ9kYGzzhZRbK+xOo=\r\n
Sec-WebSocket-Protocol: echo.v1\r\n
\r\n
[81 0d 77 65 6c 63 6f 6d 65 2d 65 61 72 6c 79]  <-- 服务端甚至可以同包发出首帧 "welcome-early"！
```

> **为什么“同包抢跑帧”必须 100% 无损？**
> 在网络协议中，TCP 是流式的，没有任何规则禁止客户端在发完 HTTP 请求后不等 101 就流水线发出首帧（0-RTT Early Data），也没有任何规则禁止服务端把 `101` 响应和首条欢迎帧合并在同一次 `Write` 里发出。
> 无论是服务端的 `http.Hijacker` 还是客户端的 `http.ReadResponse(bufio.NewReader(conn), req)`，内部都会从底层 `net.Conn` 一次性多读（比如 4096 字节）到内存缓冲区。**如果你把 `bufio.Reader` 丢了，这些多读出来的帧字节就永远人间蒸发了！**

---

## 四、协议不变量与安全红线（RFC 6455 §4 & §10）

| 安全 / 合规红线 | 背后的攻击面或真实互操作痛点 | 期望的可观测行为 |
| :--- | :--- | :--- |
| **1. HTTP 方法必须为 `GET` 且协议至少为 `HTTP/1.1`** | HTTP/1.0 不支持 `Upgrade` 语义；允许 `POST` 等方法会扩大跨站表单提交攻击面。 | 非 `GET` 返回 HTTP `405`；版本不足返回 `400` |
| **2. `Origin` 校验（防 CSWSH）** | 恶意网页 `evil.com` 打开 `new WebSocket("wss://bank.com/ws")` 时，浏览器会自动带上 `bank.com` 的 Cookie，但会把 `Origin` 设为 `https://evil.com`。 | `CheckOrigin` 返回 `false` 时，服务端写回 HTTP `403` 并返回 `ErrForbiddenOrigin` |
| **3. `Connection` / `Upgrade` 按逗号 token 匹配** | Firefox 等浏览器默认发送 `Connection: keep-alive, Upgrade`；若用 `strings.EqualFold(val, "Upgrade")` 会导致真实浏览器全部握手失败！ | 使用 token 级大小写不敏感匹配（可参考 `HasHeaderToken`） |
| **4. `Sec-WebSocket-Key` 必须解码为精确 16 字节** | 防止畸形或空挑战值削弱防缓存重放保障。 | 非合法 Base64 或解码长度 `!= 16` 返回 HTTP `400` |
| **5. `Sec-WebSocket-Version` 必须等于 `13`** | 告知旧版本客户端服务端支持的唯一版本。 | 返回 HTTP `426` 且响应头携带 `Sec-WebSocket-Version: 13`，返回 `ErrUnsupportedVersion` |
| **6. 客户端必须严格校验 101 响应与 `Accept` 暗号** | 防止连到不支持 WebSocket 的普通 HTTP 反向代理（返回 `200`/`301`）或中间人篡改响应后，客户端傻傻往 HTTP 连接里发二进制帧。 | 任意一项不匹配关闭连接并返回 `ErrBadHandshake` |
| **7. 子协议协商不可越权** | 客户端只请求了 `["chat"]`，若服务端擅自回复 `Sec-WebSocket-Protocol: evil-proto`，客户端必须拒绝建连，防止双方应用层语义错位。 | 客户端关闭连接并返回 `ErrSubprotocolMismatch` |

---

## 五、文件地图与已提供代码的设计缘由

### 5.1 文件地图

| 文件 | 状态 | 职责说明 |
| :--- | :--- | :--- |
| [protocol.go](./protocol.go) | **已提供** | 定义 `MagicGUID`、`WebSocketVersion`、`HandshakeResult`、`Upgrader`、`Dialer`、哨兵错误，以及参考辅助函数 `HasHeaderToken` |
| [handshake.go](./handshake.go) | **待你实现** | 仅含最小可编译空壳，由你自主设计内部结构并实现 `ComputeAcceptKey`、`Upgrader.Upgrade`、`Dialer.Dial` 与无损预读连接包装 |
| [handshake_test.go](./handshake_test.go) | **已提供** | 覆盖 RFC 向量、Dialer↔Upgrader+Lab 1 互通、服务端全部 4xx/101 校验、CSWSH 拦截、双端抢跑帧无损验证 |
| [HANDSON.md](./HANDSON.md) | **已提供** | 零依赖前置实操手册，手工验算暗号并复现 `bufio.Reader` 预读吞字节 |

### 5.2 为什么已提供的 [protocol.go](./protocol.go) 要这样设计？

1. **为什么 `Upgrade` 和 `Dial` 返回 `*HandshakeResult`（内含 `net.Conn`），而不是直接返回 `*lab01_conn.Conn`？**
   - 保持依赖方向严格**单向且无环**：`lab01_framing`（最底层）← `lab02_handshake`（依赖纯 `net/http`）← `lab01_conn`（依赖 `lab01_framing`）← `lab02_concurrency`（组合 `lab02` + `lab03`）。
   - 同时，把 `HandshakeResult.Conn` 抽象为标准 `net.Conn`，意味着任何上层模块（包括直接用 Lab 1 `Framer` 跑单元测试）都能直接复用握手结果，无需耦合会话状态机。
2. **为什么 `Upgrader.CheckOrigin` 默认采用同源校验，而不是像某些教程那样默认 `return true`？**
   - 安全默认（Secure by Default）：默认放行所有 Origin 是真实生产事故中 CSWSH 漏洞的头号元凶。同时对**没有 `Origin` 头**的请求（例如 Go CLI、服务端间调用、`curl`）默认放行，兼顾了浏览器安全与非浏览器客户端的易用性。
3. **为什么 `Dialer` 接收 `context.Context` 且支持 `HandshakeTimeout`？**
   - 网络握手涉及 DNS 解析、TCP 三次握手和 HTTP 往返，随时可能因为网络黑洞或调用方取消而需要中断。通过 `ctx` + `HandshakeTimeout` 联合控制底层 `net.Dialer.DialContext` 与 `conn.SetDeadline`，并在握手成功后**务必清除握手阶段的 Deadline**（否则后续长连接会在 2 秒后莫名超时！），是编写健壮网络客户端的必修课。

---

## 六、接口契约、设计缘由与思考脚手架（无伪代码剧透）

### 6.1 `ComputeAcceptKey(challengeKey string) string`

- **设计缘由**：将 RFC 6455 §4.2.2 的确定性挑战-响应计算抽为纯函数，客户端和服务端共享同一份零副作用实现，避免双端各自拼错 GUID。
- **接口契约与不变量**：
  - 对 `challengeKey` 原始字符串（不做 Base64 解码）拼接 `MagicGUID`，计算 SHA-1 摘要后再做标准 Base64 编码返回。
  - 输入 `"dGhlIHNhbXBsZSBub25jZQ=="` 必须返回 `"s3pPLMBiTxaQ9kYGzzhZRbK+xOo="`。

### 6.2 `(*Upgrader).Upgrade(w http.ResponseWriter, r *http.Request) (*HandshakeResult, error)`

- **设计缘由**：遵循 Go `net/http` 生态惯例，让 WebSocket 端点能像普通 `http.Handler` 一样挂在任意路由器与中间件（日志、鉴权、限流）之后，仅在确认升级通过的最后一刻才 `Hijack()` 接管底层连接。
- **接口契约与不变量**：
  - **拒绝请求时必须写回规范 HTTP 状态码并返回对应错误**：
    - 非 `GET` → HTTP `405` + `ErrBadHandshake`；
    - HTTP 版本低于 `1.1` → HTTP `400` + `ErrBadHandshake`；
    - `Origin` 未通过校验 → HTTP `403` + `ErrForbiddenOrigin`；
    - `Sec-WebSocket-Version` 非 `"13"` → 响应头写 `Sec-WebSocket-Version: 13`，状态码 `426` + `ErrUnsupportedVersion`；
    - 缺少合法 `Upgrade: websocket`、`Connection: Upgrade`（含多 token 形式）或 `Sec-WebSocket-Key`（Base64 解码后非精确 16 字节）→ HTTP `400` + `ErrBadHandshake`。
  - **子协议协商**：解析客户端请求头中的候选列表，若与 `u.Subprotocols` 存在交集，选中一个写入响应头 `Sec-WebSocket-Protocol` 并填入 `HandshakeResult.Subprotocol`；若无交集或双方未配置，则不发送该响应头且 `Subprotocol == ""`。
  - **接管与无损移交**：通过 `http.Hijacker` 接管连接（不支持时返回 `ErrHijackNotSupported`），写回完整 `101 Switching Protocols` 响应并 `Flush()`；返回的 `HandshakeResult.Conn` 必须保留 `bufio.Reader` 中已预读的全部字节，绝不丢失客户端抢跑帧。
- **思考脚手架**：
  1. 在调用 `Hijack()` 之前，如果你用 `http.Error` 返回了 4xx 错误，一切都很简单；但**一旦 `Hijack()` 成功**，你还能用 `w.Header().Set(...)` 和 `w.WriteHeader(101)` 写响应吗？应该往哪里写 `101` 响应，写完后需要注意什么？
  2. 如果客户端在 `Sec-WebSocket-Key` 中故意传入带有额外空白或错误 padding 的字符串，标准库 `base64.StdEncoding.DecodeString` 的行为是什么？
  3. 如何设计一个极简的 `bufferedConn`（嵌入 `net.Conn`）来包装 `bufio.Reader` 里的预读字节？如果 `br.Buffered() == 0`，是否还有必要保留 `bufio.Reader` 包装层，还是可以直接返回原 `net.Conn`？

### 6.3 `(*Dialer).Dial(ctx context.Context, rawURL string) (*HandshakeResult, error)`

- **设计缘由**：让 Go 客户端能够不依赖第三方库，直接向任意 RFC 6455 服务端发起合规握手，并对称地验证服务端身份与预读数据。
- **接口契约与不变量**：
  - 支持 `ws://`（默认端口 80，本 Lab 重点）及 `wss://`（默认端口 443，可选支持 TLS）；非法 URL 或非 `ws`/`wss` scheme 返回 `ErrBadHandshake`。
  - 生成 16 字节随机 Nonce（优先读 `d.KeySource`，为 `nil` 时用 `crypto/rand.Reader`）并 Base64 编码为 `Sec-WebSocket-Key`。
  - 发送规范的 HTTP/1.1 `GET` Upgrade 请求（正确处理空路径默认为 `/`、保留 query string、附加 `d.Header` 与 `d.Subprotocols`）。
  - 严格校验服务端响应：状态码必须为 `101`，`Upgrade` 含 `websocket`，`Connection` 含 `Upgrade`，`Sec-WebSocket-Accept` 严格等于 `ComputeAcceptKey(key)`；任意不符时**关闭底层连接**并返回 `ErrBadHandshake`。
  - 若服务端返回了 `Sec-WebSocket-Protocol`，必须验证它确实在 `d.Subprotocols` 候选中，否则**关闭底层连接**并返回 `ErrSubprotocolMismatch`。
  - 握手成功后必须**清除握手超时 Deadline**，且返回的 `HandshakeResult.Conn` 必须完整保留 `http.ReadResponse` 时 `bufio.Reader` 预读进来的服务端抢跑帧字节！
- **思考脚手架**：
  1. 为什么在 `Dial` 握手失败的**每一条错误返回路径**上，都必须确保关闭已经拨通的 TCP `conn`？如果不关会造成什么后果？
  2. `http.ReadResponse(br, req)` 读完 `101` 响应后，如果服务端同包紧跟了 15 字节的 WebSocket 欢迎帧，这 15 字节此刻正躺在哪里？你如何像服务端 `Hijack` 一样把它无损交给调用方？
  3. 如果 `Dialer.Header` 中用户手动设置了 `Origin` 或 `Authorization`，你在构造请求时如何避免把这些头覆盖掉，又如何避免重复发送两份 `Host` 或 `Upgrade` 头？

---

## 七、测试分层、验收命令与调试手册

### 7.1 测试分层结构（[handshake_test.go](./handshake_test.go)）

| 测试层级 | 测试函数 | 验证的核心能力 |
| :--- | :--- | :--- |
| **Level 1：标准向量** | `TestComputeAcceptKey_RFCVector` | RFC 6455 §1.3 官方 `Sec-WebSocket-Accept` 计算 |
| **Level 1：双端 + Lab 1 联调** | `TestHandshake_EndToEndWithFramer` | `Dialer` 与 `Upgrader` 完整握手、子协议协商，并立即通过 Lab 1 `Framer` 互发文本帧 |
| **Level 2：服务端合规与安全** | `TestUpgrader_ValidationAndSecurity` | 405 非 GET、426 版本协商、400 非 16B Key、403 CSWSH 跨站拦截、Firefox 多 token `Connection` 放行 |
| **Level 2：服务端无损 Hijack** | `TestUpgrader_LosslessHijackWithPipelinedFrame` | 客户端同包抢跑帧在 `Upgrader.Upgrade` 后 100% 完整送达 `Framer.ReadFrame` |
| **Level 2：客户端防御与无损读取** | `TestDialer_RejectsInvalidServerResponsesAndPreservesEarlyData` | 拦截错误 `Accept`、拦截未请求的子协议、保留服务端 101 同包抢跑帧 |

### 7.2 验收命令

```bash
# 先跑核心向量与端到端联调
go test -race -v -run TestComputeAcceptKey ./websocket/lab02_handshake/...
go test -race -v -run TestHandshake_EndToEndWithFramer ./websocket/lab02_handshake/...

# 运行 Lab 2 全部验收测试
go test -race -v ./websocket/lab02_handshake/...
```

### 7.3 调试手册（Debugging Playbook）

1. **`TestUpgrader_LosslessHijackWithPipelinedFrame` 超时**：99% 是因为 `Hijack()` 返回的 `*bufio.ReadWriter` 被忽略了，或者你在写 `101` 响应后忘记 `rw.Flush()` 导致响应还滞留在内存缓冲里。
2. **`TestUpgrader_ValidationAndSecurity` 中 `http.ReadResponse` 报 EOF**：说明服务端校验失败时直接 `return err` 却忘了先向 `w` 写入 HTTP 错误状态码（如 `http.Error`）。
3. **`TestDialer` 遇到 `http.ReadResponse` 解析卡住**：检查 `Dial` 发出的 HTTP 请求头末尾是否漏了空行 `\r\n\r\n`，或者请求行里的 `Host` 缺失。

---

## 八、工程权衡与主流生产库对照

- **`gorilla/websocket`**：`Upgrader` 提供了 `ReadBufferSize`/`WriteBufferSize` 以及 `WriteBufferPool`，在 `Hijack()` 后复用 `net/http` 的读缓冲或替换成可回收池化缓冲，且默认 `CheckOrigin` 同样采用同源检查。
- **`coder/websocket`**：原生支持 **HTTP/2 Extended CONNECT（RFC 8441）**，当底层是 HTTP/2 时不再 `Hijack` 整条 TCP 连接，而是直接把单条 HTTP/2 Stream 包装成 WebSocket 通道。
- **TLS (`wss://`) 与反向代理**：生产环境中客户端往往连向 Nginx/Cloudflare，Nginx 需显式配置 `proxy_http_version 1.1`、`proxy_set_header Upgrade $http_upgrade` 和 `proxy_set_header Connection "upgrade"`，否则逐跳头会被剥离导致握手退化为普通 HTTP 400。

---

## 九、深度思考题

1. **为什么浏览器允许跨站发起 WebSocket 连接却要服务端自己靠 `Origin` 防御，而不是像 `fetch()` 那样由浏览器先发一个 `OPTIONS` 预检请求（CORS Preflight）？**
2. **思考 0-RTT Early Data 代理隧道技巧**：前面在 [第一性原理文档](../prereq/websocket_first_principles.md) 中提到，某些高性能 WebSocket 隧道会把客户端的首包载荷塞进 `Sec-WebSocket-Protocol` 请求头里一起发过去，以省掉 1 个 RTT 的握手往返。这样做在协议合规性、URL/Header 长度限制和代理兼容性上分别有哪些风险？
3. **如果一个恶意的客户端连接服务端发送了一个合法的 HTTP Upgrade 请求，但故意以每秒 1 字节的速度发送请求头（Slowloris 攻击），你的服务端该在哪个层级、用什么超时参数来防御？**
