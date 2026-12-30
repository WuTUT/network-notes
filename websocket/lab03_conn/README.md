# Lab 3：消息分片重组、UTF-8 校验、控制帧插队与优雅关闭状态机（Session FSM）

> **动手写代码前强烈建议先做 5 分钟实操**：阅读 [Lab 3 前置实操手册](./HANDSON.md)，亲眼看懂跨分片 UTF-8 汉字被截断的现象，以及 Close 帧 `0 / 1 / 2+N` 字节载荷的语义区别。  
> **与前序 Lab 的衔接**：你已经在 [Lab 1](../lab01_framing/README.md) 完成了底层帧编解码（`Framer`），在 [Lab 2](../lab02_handshake/README.md) 完成了 HTTP Upgrade 握手。本 Lab 在 `Framer` 之上构建完整的 **RFC 6455 会话状态机（`Conn`）**。

---

## 目录

1. [一、为什么帧层之上还需要会话层？Lab 1 留下的 4 个真实难题](#一为什么帧层之上还需要会话层lab-3-留下的-4-个真实难题)
2. [二、全景图与术语速查表（阅读零突兀）](#二全景图与术语速查表阅读零突兀)
3. [三、端到端状态流转追踪：跨分片中文 + 中途 Ping 插队 + 优雅挥手](#三端到端状态流转追踪跨分片中文--中途-ping-插队--优雅挥手)
4. [四、协议不变量与对抗性威胁模型（RFC 6455 §5.4 / §5.5 / §7 / §8）](#四协议不变量与对抗性威胁模型rfc-6455-54--55--7--8)
5. [五、文件地图与已提供代码的设计缘由](#五文件地图与已提供代码的设计缘由)
6. [六、接口契约、设计缘由与思考脚手架（无伪代码剧透）](#六接口契约设计缘由与思考脚手架无伪代码剧透)
7. [七、测试分层、验收命令与调试手册](#七测试分层验收命令与调试手册)
8. [八、工程权衡与主流生产库对照](#八工程权衡与主流生产库对照)
9. [九、深度思考题](#九深度思考题)

---

## 一、为什么帧层之上还需要会话层？Lab 1 留下的 4 个真实难题

拿到 Lab 1 的 `Framer` 后，如果你直接让业务代码去调 `ReadFrame()`，很快就会遇到 4 个靠“单帧解析”根本解决不了的协议级难题：

1. **一条逻辑消息可能被切成 N 帧（Fragmentation）**：对端流式生成一段 10 MB 的 JSON 时，事先不知道总长度，于是先发 `[FIN=0, OpText]`，接着连发几十个 `[FIN=0, OpContinuation]`，最后发 `[FIN=1, OpContinuation]`。业务层只想收到一条完整的消息，不想自己维护分片拼装状态。
2. **控制帧随时可能“插队”（Interleaving）**：大消息传到第 12 个分片时，网络保活定时器响了，对端立刻插队发来一个 `[FIN=1, OpPing]`。接收端必须在**不破坏当前分片重组缓冲**的前提下，立刻回复相同载荷的 `Pong`！
3. **跨分片的 UTF-8 陷阱**：RFC 6455 允许把一个 3 字节汉字拆到两个分片里，但又要求整条 Text 消息（和 Close 原因）必须是合法 UTF-8，否则必须发 `Close(1007)` 断链。
4. **优雅关闭是一场双向状态机（Closing Handshake）**：不是粗暴地 `tcpConn.Close()`，而是发 Close 帧（带合法状态码）→ 等待对端回显或立即响应对端 Close → 禁止继续发数据帧 → 幂等释放资源。

---

## 二、全景图与术语速查表（阅读零突兀）

### 2.1 `Conn` 内部双通道分拣与生命周期状态机全景

> **形象类比：物流分拣中心的“大件拼装区”与“加急快车道”**
> - **数据帧（`OpText` / `OpBinary` / `OpContinuation`）** 进入**大件拼装区（Reassembly Buffer）**：首片登记类型并开箱，续片依次拼入，直到看到 `FIN=1` 封箱检查总重量（`ReadLimit`）和文字规范（UTF-8）后，才交付给上层业务 `ReadMessage()`。
> - **控制帧（`OpPing` / `OpPong` / `OpClose`）** 走**独立加急快车道（Control Fast Path）**：哪怕大件拼装区正拼到一半，控制帧也绝不碰拼装区的箱子，直接就地处理（自动回 Pong、触发 Pong 回调、或驱动 Close 状态机）！

```text
                       ┌───────────────────────────────┐
                       │   底层 lab01_framing.Framer    │
                       └───────────────┬───────────────┘
                                       │ ReadFrame()
                                       ▼
                        ┌──────────────────────────────┐
                        │     opcode.IsControl() ?     │
                        └──────┬───────────────┬───────┘
                          YES  │               │ NO (Data Frame)
                               ▼               ▼
              ┌─────────────────────────┐  ┌─────────────────────────────┐
              │    控制帧加急快车道      │  │     分片重组状态机 (FSM)     │
              │  • Ping -> 自动回 Pong  │  │  • 空闲态: 只接 Text/Binary │
              │  • Pong -> 调 OnPong    │  │  • 拼装态: 只接 Continuation │
              │  • Close -> 校验码&回显  │  │  • 累加长度 <= ReadLimit    │
              │             退出读循环   │  │  • FIN=1 -> Text 验 UTF-8   │
              └─────────────────────────┘  └──────────────┬──────────────┘
                                                          │ 交付完整消息
                                                          ▼
                                                    ReadMessage()

  连接生命周期 FSM:
  [ OPEN ] ──(本端 Close / 收到对端 Close)──► [ CLOSING ] ──(双向完成 / 底层关闭)──► [ CLOSED ]
```

### 2.2 本节核心术语与状态码速查表

| 术语 / 状态码 | 规范出处 | 一句话精准说明 |
| :--- | :--- | :--- |
| **分片（Fragmentation）** | RFC 6455 §5.4 | 将单条消息拆为 `1` 个首帧（`OpText`/`OpBinary`, `FIN=0`）+ `0..N` 个中间帧（`OpContinuation`, `FIN=0`）+ `1` 个尾帧（`OpContinuation`, `FIN=1`）。 |
| **控制帧插队（Interleaving）** | RFC 6455 §5.4 | 允许 `Ping`/`Pong`/`Close` 插入在任意两个数据分片之间，且绝不重置或污染正在进行的分片重组。 |
| **`ReadLimit`（消息上限）** | RFC 6455 §10.4 | 限制一条完整消息（所有分片累加）的最大字节数；超限时必须发 `1009 Message Too Big` 防分片 OOM 攻击。 |
| **`CloseError`** | 本 Lab API | 正常收到对端合法 `Close` 帧时，`ReadMessage()` 返回的结构化错误，携带对端 `Code` 与 `Reason`。 |
| **`1000` Normal Closure** | RFC 6455 §7.4.1 | 正常业务结束关闭。 |
| **`1002` Protocol Error** | RFC 6455 §7.4.1 | 协议违规：非法分片序列、1 字节 Close 载荷、线上出现禁用状态码等。 |
| **`1005` / `1006` / `1015`** | RFC 6455 §7.4.1 | **仅限本地 API 表达语义，严禁写入网线 Close 帧！** 若对端在线上发来这些码，必须立刻判为 `1002 Protocol Error`。 |
| **`1007` Invalid Payload** | RFC 6455 §7.4.1 | Text 消息或 Close 原因包含非法 UTF-8 字节序列。 |
| **`1009` Message Too Big** | RFC 6455 §7.4.1 | 重组后的消息大小超出本端设置的 `ReadLimit`。 |

---

## 三、端到端状态流转追踪：跨分片中文 + 中途 Ping 插队 + 优雅挥手

观察服务端 `Conn.ReadMessage()` 在面对一条被拆成 3 片的 `"世界"`（UTF-8 为 `E4 B8 96 E7 95 8C`）与中途插队 `Ping` 时的精确状态演进：

```text
初始状态: state = OPEN, inFragment = false, msgOp = 0, buf = []

帧 1 到达: [FIN=0, OpText, Payload={0xE4}]
  -> 非控制帧 & inFragment==false & OpText 合法
  -> 状态更新: inFragment = true, msgOp = OpText, buf = [0xE4] (len=1 <= ReadLimit)
  -> FIN==false，继续循环读下一帧（此时不验 UTF-8，因为 0xE4 只是汉字首字节！）

帧 2 到达: [FIN=1, OpPing, Payload="mid-ping"]
  -> 控制帧！走快车道，完全不触碰 inFragment / msgOp / buf！
  -> 自动向对端写出 [FIN=1, OpPong, Payload="mid-ping"]
  -> 继续循环读下一帧

帧 3 到达: [FIN=0, OpContinuation, Payload={0xB8}]
  -> 非控制帧 & inFragment==true & OpContinuation 合法
  -> buf 追加 -> [0xE4, 0xB8] (len=2 <= ReadLimit)
  -> FIN==false，继续循环读下一帧

帧 4 到达: [FIN=1, OpContinuation, Payload={0x96, 0xE7, 0x95, 0x8C}]
  -> 非控制帧 & inFragment==true & OpContinuation 合法
  -> buf 追加 -> [0xE4, 0xB8, 0x96, 0xE7, 0x95, 0x8C] (len=6 <= ReadLimit)
  -> FIN==true！重置 inFragment = false
  -> msgOp == OpText -> 执行 utf8.Valid(buf) == true ("世界")！
  -> 返回 (OpText, []byte("世界"), nil)
```

---

## 四、协议不变量与对抗性威胁模型（RFC 6455 §5.4 / §5.5 / §7 / §8）

| 协议不变量 | 攻击者如何破坏它？ | 正确防御行为 |
| :--- | :--- | :--- |
| **1. 分片状态机严格合法** | ① 空闲态直接发 `OpContinuation`；② 正在分片中途（前序 `FIN=0` 未结束）突然发新的 `OpText` 或 `OpBinary`。 | 立刻向对端发送 `Close(1002)`，关闭连接并返回 `ErrProtocol`。 |
| **2. 分片累加长度防 OOM** | 攻击者每帧只发 1 KB（轻松绕过单帧上限），但连发 100 万个 `FIN=0` 续片耗尽服务器内存。 | **每收到一个分片就先检查 `int64(len(buf)) + int64(len(frame.Payload)) > readLimit`**，超限立刻发 `Close(1009)` 并返回 `ErrMessageTooBig`，绝不先把超长数据追加进缓冲！ |
| **3. UTF-8 严格校验（Text & Close Reason）** | 发来过长编码（overlong encoding 如 `0xC0 0xAF`）、孤立代理项（UTF-16 surrogate）或截断多字节序列；同时**不得误杀 Binary 消息**里的任意二进制字节。 | 仅对 `OpText` 消息和 `Close` 原因执行 `utf8.Valid`；失败则发 `Close(1007)` 并返回 `ErrInvalidUTF8`。 |
| **4. Close 载荷与状态码严格合法** | 发来 1 字节 Close 载荷、或在线上发送 `1005`/`1006`/`1015`/`999`/`5000` 等非法状态码。 | 1 字节或非法状态码 → 回发 `Close(1002)` 并返回 `ErrProtocol`；0 字节 → 合法，回发 `Close(1000)` 或空 Close 并返回 `&CloseError{Code: CloseNoStatusReceived}`。 |
| **5. 写路径互斥（Ping 自动回复 vs 业务 Write）** | `ReadMessage` 收到 `Ping` 自动回写 `Pong` 时，如果另一协程正在调 `WriteMessage`，无锁并发写底层流会导致两帧字节交错撕裂！ | `Conn` 内部必须保护写路径（写锁），确保控制帧回复与业务写入在网线上严格以完整帧为单位串行写出。 |

---

## 五、文件地图与已提供代码的设计缘由

### 5.1 文件地图

| 文件 | 状态 | 职责说明 |
| :--- | :--- | :--- |
| [protocol.go](./protocol.go) | **已提供** | 定义 `CloseCode`、`CloseError`、`ConnConfig`、哨兵错误，以及参考函数 `IsValidWireCloseCode` 与 `FormatClosePayload` |
| [conn.go](./conn.go) | **待你实现** | 仅含最小可编译空壳，由你自主设计内部状态机、缓冲、写锁与 `Conn` 全部方法 |
| [conn_test.go](./conn_test.go) | **已提供** | 基于 `net.Pipe()` 的零延迟本地测试，覆盖基本收发、跨分片 UTF-8 + 插队 Ping、Autobahn 5.x/6.x/7.x 违规与优雅关闭 FSM |
| [HANDSON.md](./HANDSON.md) | **已提供** | 零依赖前置实操手册，验证跨分片 UTF-8 与 Close 载荷边界 |

### 5.2 为什么已提供的 [protocol.go](./protocol.go) 要这样设计？

1. **为什么 `NewConn` 接收 `io.ReadWriteCloser` 而不是强制要求 `*lab02_handshake.HandshakeResult`？**
   - `net.Conn`、`net.Pipe()` 和 `HandshakeResult.Conn` 全部实现 `io.ReadWriteCloser`。这样 Lab 3 的所有状态机测试都能用内存级同步管道 `net.Pipe()` 在几毫秒内完成，无需每次都启动 HTTP 服务器做握手；而在 Lab 4 或真实应用中，直接把 Lab 2 握手返回的 `res.Conn` 传进 `NewConn` 即可无缝组合！
2. **为什么 `OnPing` 和 `OnPong` 设计为可插拔回调，且 `OnPing` 默认自动回 `Pong`？**
   - RFC 6455 §5.5.2 强制要求收到 Ping 必须尽快回 Pong，将其设为默认行为可遵循“零配置即合规”；同时暴露 `SetPongHandler` 是为了给 **Lab 4（心跳探活）** 留出标准扩展点（收到 Pong 时重置读超时截止时间）。
3. **为什么 `ReadMessage()` 在收到对端合法 Close 帧时返回 `*CloseError`（作为 `error`），而不是返回一个特殊的 `OpClose` 消息？**
   - 正常业务循环只需写 `op, msg, err := conn.ReadMessage(); if err != nil { ... }`，调用方通过 `errors.As(err, &closeErr)` 就能区分「正常对端挥手关闭」与「底层网络异常或协议错误」，与 `gorilla/websocket` 的设计理念一脉相承。

---

## 六、接口契约、设计缘由与思考脚手架（无伪代码剧透）

### 6.1 `NewConn(rwc io.ReadWriteCloser, cfg ConnConfig) (*Conn, error)`

- **设计缘由**：在会话对象创建时初始化底层 `lab01_framing.Framer` 与默认上限，将所有参数校验前置。
- **接口契约与不变量**：
  - `rwc` 不可为 `nil`；`cfg.Role` 必须合法（透传底层 `NewFramer` 校验）。
  - `cfg.ReadLimit <= 0` 时默认使用 `DefaultReadLimit`（1 MiB）。
  - 底层 `Framer` 的单帧上限需与 `ReadLimit` 协调（思考：如果 `cfg.MaxFrameSize == 0`，它应该设为多少？如果设得比 `ReadLimit` 小会怎样？）。

### 6.2 `(*Conn).ReadMessage() (lab01_framing.Opcode, []byte, error)`

- **设计缘由**：把“多帧分片重组 + 控制帧插队调度 + UTF-8 校验 + 违规自动发 Close”全部收敛在一个阻塞式读泵中，向上层提供干净的「消息级」抽象。
- **接口契约与不变量**：
  - 成功时只返回 `OpText` 或 `OpBinary` 以及完整重组后的消息载荷。
  - **控制帧透明处理**：遇到 `OpPing` 时调用 `OnPing`（若为 nil 则默认自动回发同载荷 `OpPong`）；遇到 `OpPong` 时调用 `OnPong`（若已注册）；遇到 `OpClose` 时校验 Close 载荷、在尚未发过 Close 时回显 Close 帧、标记连接关闭并返回对应错误（合法 Close 返回 `*CloseError`，非法 Close 返回 `ErrProtocol` 或 `ErrInvalidUTF8`）。
  - **严格违规响应**：
    - 底层 `Framer.ReadFrame()` 返回线格式违规错误（如 `ErrReservedBits`、`ErrUnknownOpcode`、`ErrFragmentedControl`、`ErrControlPayloadTooLarge`、`ErrMaskViolation`、`ErrInvalidPayloadLen`）→ 发送 `Close(1002)` 并关闭连接；遇到 `ErrFrameTooLarge` → 发送 `Close(1009)` 并返回 `ErrMessageTooBig`；
    - 分片顺序非法 → 发送 `Close(1002)` 并返回 `ErrProtocol`；
    - 重组总长度超过 `ReadLimit` → 发送 `Close(1009)` 并返回 `ErrMessageTooBig`；
    - 完整 `OpText` 消息含非法 UTF-8 → 发送 `Close(1007)` 并返回 `ErrInvalidUTF8`。
  - **并发契约**：遵循 WebSocket 经典并发模型——同一时刻只允许**单个读协程**调用 `ReadMessage()`，但允许与其他协程的 `WriteMessage` / `Ping` / `Close` 并发执行（无 `-race` 数据竞争）。
- **思考脚手架**：
  1. 当 `ReadMessage` 检测到协议违规（比如 `ErrInvalidUTF8`）并尝试向对端发送 `Close(1007)` 时，发送动作本身也可能失败（比如对端已经粗暴断了 TCP）。此时应该忽略发送 Close 的错误，还是覆盖掉原本的 `ErrInvalidUTF8`？
  2. 如果客户端在发送 `Close` 帧时给了空载荷（0 字节），你应该返回什么 `CloseCode` 放在 `*CloseError` 里？又应该往网线上回发什么 Close 帧（提醒：千万别把 `1005` 写回网线上！）？
  3. 当 `SetReadLimit` 在运行期间被调用时，如何保证与正在读取的协程之间没有数据竞争（`-race`）？

### 6.3 `WriteMessage`、`WriteFragmented`、`Ping`、`Pong`

- **设计缘由**：明确区分“数据消息发送”与“控制帧发送”，并在写路径内部提供帧级串行互斥，防止多协程同时写导致帧字节撕裂。
- **接口契约与不变量**：
  - `WriteMessage(op, payload)` 与 `WriteFragmented(op, payload, fragmentSize)` 只接受 `OpText` 或 `OpBinary`，否则返回 `ErrInvalidMessageType`。
  - `WriteFragmented` 在 `fragmentSize <= 0` 或 `len(payload) <= fragmentSize` 时可退化为单帧写出；需要切分时，首帧使用 `op` 且 `FIN=false`，中间帧使用 `OpContinuation` 且 `FIN=false`，尾帧使用 `OpContinuation` 且 `FIN=true`。
  - 若连接已进入关闭或已关闭状态，上述写方法必须拒绝写出并返回 `ErrConnClosed`。
  - **并发安全与原子性**：同一 `Conn` 上并发调用 `WriteMessage`、`WriteFragmented`、`Ping`、`Pong`、`Close` 时，底层帧流绝不允许出现字节交错，且一条 `WriteFragmented` 的多个数据分片之间不应被另一条 `WriteMessage` 的数据帧插入打断！
- **思考脚手架**：
  - 仔细读上面最后一句：**如果协程 A 正在调用 `WriteFragmented` 发送一个 5 分片的大消息，同时协程 B 调用 `WriteMessage` 发送另一条消息，锁的粒度应该加在「每一帧」上，还是加在「整次多片写出」上？** 如果只锁单帧会发生什么协议灾难？

### 6.4 `(*Conn).Close(code CloseCode, reason string) error`

- **设计缘由**：实现 RFC 6455 §7 的优雅关闭入口，并确保业务层 `defer conn.Close(...)` 多次调用安全无副作用。
- **接口契约与不变量**：
  - **幂等且线程安全**：多次并发调用 `Close` 不会重复发送多条 Close 帧，也不会触发 panic。
  - 若尚未向对端发送过 Close 帧，尝试写出一条 `OpClose` 帧（若传入的 `code` 不是合法的线上状态码，应回退为 `CloseNormalClosure` 或由调用方保证合规），随后关闭底层 `rwc` 并标记连接为已关闭。
  - 调用后，任何后续 `WriteMessage` / `Ping` 等写操作均返回 `ErrConnClosed`。

---

## 七、测试分层、验收命令与调试手册

### 7.1 测试分层结构（[conn_test.go](./conn_test.go)）

| 测试层级 | 测试函数 | 验证的核心能力 |
| :--- | :--- | :--- |
| **Level 1：基础与分片往返** | `TestConn_BasicAndFragmentedRoundTrip`<br>`TestConn_PingPongHandler` | 文本/二进制往返（含非 UTF-8 二进制）、`WriteFragmented` 多片重组、`Ping`/`Pong` 自动回复与回调 |
| **Level 2：Autobahn 5.x** | `TestConn_FragmentedUTF8WithInterleavedPing` | 3 字节汉字跨 3 个分片 + 中途插队 `Ping` 立即获 `Pong` 且重组无损 |
| **Level 2：Autobahn 5.x / 6.x / 10.4** | `TestConn_ProtocolViolationsSendProperCloseCode` | 孤立续片(`1002`)、未完结开新消息(`1002`)、文本非法 UTF-8(`1007`)、分片超限(`1009`) |
| **Level 2：Autobahn 7.x** | `TestConn_CloseHandshakeAndInvalidCloseFrames` | 优雅关闭回显、幂等关闭、关后禁写、1 字节 Close(`1002`)、禁用码 `1005/1006/1015/999`(`1002`)、非法 UTF-8 原因(`1007`) |

### 7.2 验收命令

```bash
# 逐项运行
go test -race -v -run TestConn_BasicAndFragmentedRoundTrip ./websocket/lab01_conn/...
go test -race -v -run TestConn_FragmentedUTF8WithInterleavedPing ./websocket/lab01_conn/...

# 运行 Lab 3 全部测试
go test -race -v ./websocket/lab01_conn/...
```

### 7.3 调试手册（Debugging Playbook）

1. **`net.Pipe()` 测试卡死（deadlock / timeout）**：`net.Pipe()` 是**零缓冲同步管道**！一端 `Write` 必须等另一端 `Read` 才能返回。如果在收到对端非法帧后，你一边发 `Close(1002)` 一边又去阻塞读对端回复，而测试协程也在等你返回，双方就会互等死锁。收到违规帧后应「写出 Close 帧 → 关闭底层连接 → 立即返回错误」。
2. **跨分片 UTF-8 测试报 `ErrInvalidUTF8`**：检查是否在 `FIN == false` 时就提前调用了 `utf8.Valid`。
3. **非法 Close 码测试没收到回复的 `Close(1002)`**：检查是不是在收到非法 Close 帧后直接 `rwc.Close()` 了，忘了先调用底层 `Framer.WriteFrame` 把 `Close(1002)` 发出去！

---

## 八、工程权衡与主流生产库对照

- **流式 UTF-8 校验 vs 全量校验**：本 Lab 在重组完成（`FIN=1`）时调用标准库 `utf8.Valid`，代码简洁且 100% 通过跨分片合法 UTF-8 场景。生产库（如配合 Autobahn 6.x Fail-Fast 用例）会实现一个确定性有限自动机（DFA，如 Bjoern Hoehrmann UTF-8 DFA），在**第一个非法字节刚到达的那个分片**就立刻 fail-fast 断链，而不用等整个大消息传完。
- **消息缓冲池化**：本 Lab 每次重组消息使用独立缓冲；高吞吐场景下可结合 `bytes.Buffer` 复位或 `sync.Pool` 降低 GC 压力（但切记不要把池化切片直接暴露给调用方长期持有）。

---

## 九、深度思考题

1. **Fail-Fast UTF-8 的安全价值**：假设服务端 `ReadLimit = 10 MiB`，恶意客户端在第 1 个 1 KB 分片里就放了非法 UTF-8 字节 `0xFF`，后面慢吞吞继续发 9.9 MB 垃圾数据。对比“收完再验”和“流式 DFA 边收边验”，两者在抗慢速资源占用上有什么区别？
2. **思考 `Close` 握手中的半关闭时机**：RFC 6455 §7.1.1 建议在双方交换完 Close 帧后，由**服务端优先关闭底层 TCP 连接**（避免客户端陷入大量 `TIME_WAIT` 状态，还是反过来？提示：查一下 TCP 四次挥手中谁主动发起 `FIN` 会进入 `TIME_WAIT`，并思考在高并发 WebSocket 网关中由谁先关 TCP 更有利！）。
3. **如果业务代码在调用 `WriteMessage` 发送 100 MB 大消息的同时，心跳协程想插队发一个 8 字节的 `Ping`，在我们的整消息写锁设计下会发生什么？** 工业界如何通过分片 + 控制帧优先队列（Lab 4 的前奏！）解决这个问题？
