# Lab 5：流式零拷贝 API（`NextReader` / `NextWriter`）与 Fail-Fast UTF-8 DFA

> **动手写代码前强烈建议先做 3 分钟实操**：阅读 [Lab 5 前置实操手册](./HANDSON.md)，直观观察增量 UTF-8 自动机如何在第一个非法字节抵达时立刻 Fail-Fast。  
> **与前序 Lab 的衔接**：在 [Lab 3（Session FSM）](../lab03_conn/README.md) 中，我们实现了整条消息级别的 `ReadMessage` / `WriteMessage`。本 Lab 把它演进为工业级流式接口，同时彻底解决“大消息撑爆内存”和“慢速非法 UTF-8 攻击”两大痛点。

---

## 目录

1. [一、为什么 `ReadMessage`/`WriteMessage` 不够用？两个大流量痛点](#一为什么-readmessagewritemessage-不够用两个大流量痛点)
2. [二、全景图与术语速查表（阅读零突兀）](#二全景图与术语速查表阅读零突兀)
3. [三、端到端追踪：常数内存自动分片写出与 Fail-Fast 拦截](#三端到端追踪常数内存自动分片写出与-fail-fast-拦截)
4. [四、协议不变量与对抗性威胁模型](#四协议不变量与对抗性威胁模型)
5. [五、文件地图与已提供代码的设计缘由](#五文件地图与已提供代码的设计缘由)
6. [六、接口契约、设计缘由与思考脚手架（无伪代码剧透）](#六接口契约设计缘由与思考脚手架无伪代码剧透)
7. [七、测试分层、验收命令与调试手册](#七测试分层验收命令与调试手册)
8. [八、工程权衡与主流生产库对照](#八工程权衡与主流生产库对照)
9. [九、深度思考题](#九深度思考题)

---

## 一、为什么 `ReadMessage`/`WriteMessage` 不够用？两个大流量痛点

当你用 Lab 3 的 `Conn` 传输小聊天消息（几百字节）时，`ReadMessage()` / `WriteMessage()` 非常顺手。但一旦业务需要传输 **50 MB 的二进制导出文件**或**流式生成的超长 JSON**，整消息 API 立刻暴露出两个结构性硬伤：

1. **内存双倍尖刺**：发送方必须先把 50 MB 完整拼成一个 `[]byte` 才能调 `WriteMessage`，接收方也必须把所有分片全部 `append` 进一个 50 MB 切片才返回给业务——100 个并发下载就能吃掉 5 GB 内存！
2. **延迟验证漏洞（非 Fail-Fast）**：恶意客户端可以在第 1 个 1 KB 的 `OpText` 分片里塞入非法 UTF-8 `0xFF`，然后慢吞吞继续发 9.9 MB 垃圾数据；如果接收端像 Lab 3 那样等 `FIN=1` 才调 `utf8.Valid`，就白白替攻击者收了 9.9 MB 废料才断开连接。

**工业界（`gorilla/websocket`、`coder/websocket`）给出的终极答案**：
- **流式写 `NextWriter(op)`**：库内维护一块固定大小的写缓冲（如 4 KiB），缓冲满就自动发 `FIN=0` 分片，用户调用 `Close()` 时发 `FIN=1` 尾片——**常数内存发无限大流**！
- **流式读 `NextReader()` + 增量 UTF-8 DFA**：一边逐片读入、一边用确定性有限自动机（DFA）实时校验每个字节，遇到非法 UTF-8 立刻发 `Close(1007)` 止损！

---

## 二、全景图与术语速查表（阅读零突兀）

### 2.1 `NextWriter` 自动分片与 `NextReader` 流式消费全景

> **形象类比：固定容量的“自动打包传送带”**
> - **`NextWriter`**：发件口配了一个容量为 4 KiB 的标准箱。你只管往传送带上倒水（`w.Write`），箱子一满自动封箱贴 `FIN=0` 发走；你按下“发完了（`w.Close()`）”按钮，哪怕最后只剩 8 字节（甚至 0 字节），也立刻贴上 `FIN=1` 发走。
> - **`NextReader`**：收件口按需开箱（`r.Read`），每过一字节就顺手过一道“1 纳秒查表安检门（UTF-8 DFA）”；中途遇到 `Ping` 照样走快车道秒回 `Pong`！

```text
  发端业务: io.Copy(w, 50MB_File)                  收端业务: io.Copy(dst, r)
                 │                                              ▲
                 ▼                                              │ r.Read(buf)
     ┌────────────────────────┐                     ┌────────────────────────┐
     │ NextWriter (固定 4KiB)  │                     │ NextReader (按需读片)   │
     │ • 满 4KiB -> FIN=0 发片 │ ═══ WebSocket ═══►  │ • 控制帧透明插队处理    │
     │ • Close() -> FIN=1 尾片 │     连续分片流       │ • 累加长度 <= ReadLimit │
     └────────────────────────┘                     │ • OpText 过 UTF-8 DFA  │
                                                    └────────────────────────┘
```

### 2.2 本节核心术语与 DFA 符号速查表

| 术语 / 常量 | 出处 | 一句话精准说明 |
| :--- | :--- | :--- |
| **DFA（确定性有限自动机）** | Bjoern Hoehrmann UTF-8 算法 | 仅靠 1 个 `uint8` 状态变量 + 2 张小查表数组，每字节 $O(1)$ 完成完整 RFC 3629 UTF-8 合法性校验。 |
| **`UTF8Accept` (`0`)** | [protocol.go](./protocol.go) | 自动机初始态与完整字符结束态：只有在 `FIN=1` 时停在 `UTF8Accept`，整条消息才算无截断合法。 |
| **`UTF8Reject` (`12`)** | [protocol.go](./protocol.go) | 拒绝态（吸收态）：一旦进入该状态，无论后面再喂什么字节都永远停在 `UTF8Reject`，触发 Fail-Fast。 |
| **`UTF8ClassTable` / `UTF8StateTable`** | [protocol.go](./protocol.go) | 256 字节等价类映射表 + 9×12 状态转移表；单步转移公式为 `state = UTF8StateTable[state + UTF8ClassTable[b]]`。 |
| **Fail-Fast UTF-8** | Autobahn 6.x 最高标准 | 不等 `FIN=1`，在第一个非法 UTF-8 字节到达的那个分片立即发 `Close(1007)` 并报错退出。 |
| **`WriteBufSize`** | `StreamConfig` | `NextWriter` 的单分片缓冲阈值（默认 4096B），决定自动分片的粒度与发端内存占用上限。 |

---

## 三、端到端追踪：常数内存自动分片写出与 Fail-Fast 拦截

### 3.1 `NextWriter` 自动切分 200 字节（`WriteBufSize = 64`）

```text
w, _ := cli.NextWriter(OpBinary)
w.Write(200B "AAA...")
  -> 写满第 1 个 64B -> 自动发出 [FIN=0, OpBinary,       len=64]
  -> 写满第 2 个 64B -> 自动发出 [FIN=0, OpContinuation, len=64]
  -> 写满第 3 个 64B -> 自动发出 [FIN=0, OpContinuation, len=64]
  -> 剩余 8B 暂存写缓冲（因为还不知道用户会不会继续 Write，不能提前设 FIN=1！）
w.Close()
  -> 冲刷缓冲里剩余的 8B -> 发出 [FIN=1, OpContinuation, len=8]
```

### 3.2 `NextReader` 面对非法首片（`FIN=0, {'o','k',0xFF}`）且永不发第 2 片

```text
收到帧 1: [FIN=0, OpText, Payload={'o','k',0xFF}]
  -> 喂入 UTF8Validator.Feed({'o','k',0xFF}):
       'o' (0x6F) -> class 0 -> state 0  (Accept)
       'k' (0x6B) -> class 0 -> state 0  (Accept)
       0xFF       -> class 8 -> state 12 (Reject!) -> Feed 立刻返回 false！
  -> 根本不等帧 2！立刻向对端发送 Close(1007)，关闭连接，并返回 ErrInvalidUTF8！
```

---

## 四、协议不变量与对抗性威胁模型

| 不变量 | 违规后果 / 攻击面 | 契约要求 |
| :--- | :--- | :--- |
| **1. 同一时刻只允许 1 个活跃 Writer / 1 个活跃 Reader** | 若上一个 `NextWriter` 未 `Close()` 就开新 `NextWriter`，两条消息的分片会交错成非法协议流。 | 上一个未关闭时再次调用返回 `ErrWriterActive` / `ErrReaderActive`。 |
| **2. 零字节消息必须发出完整单帧** | 用户调用 `NextWriter(OpText)` 后直接 `w.Close()`，若什么都不发，对端会永远少收一条空消息。 | 发出 `[FIN=1, OpText, len=0]`。 |
| **3. 截断的多字节字符在 `FIN=1` 时必须拦截** | 恶意客户端只发 `0xE4 0xB8` 就置 `FIN=1`：`Feed()` 返回 `true`（期待第 3 字节），但 `Valid()` 为 `false`！ | `FIN=1` 结束时必须检查 `v.Valid()`，不通过则发 `Close(1007)` 返回 `ErrInvalidUTF8`。 |
| **4. 跨分片累加长度守卫 `ReadLimit`** | 即使采用流式消费，仍需防止无限分片流绕过总消息大小限制。 | 每读入一个分片累加计数，超限立即发 `Close(1009)` 并返回 `ErrMessageTooBig`。 |

---

## 五、文件地图与已提供代码的设计缘由

| 文件 | 状态 | 职责说明 |
| :--- | :--- | :--- |
| [protocol.go](./protocol.go) | **已提供** | 定义 `StreamConfig`、哨兵错误，以及 Bjoern Hoehrmann UTF-8 DFA 查表常量（`UTF8ClassTable`、`UTF8StateTable`） |
| [utf8.go](./utf8.go) | **待你实现** | 仅含最小可编译空壳，由你实现 `UTF8Validator` 的 `Feed` / `Valid` / `Reset` |
| [stream_conn.go](./stream_conn.go) | **待你实现** | 仅含最小可编译空壳，由你自主设计内部缓冲、活跃态保护与 `NextWriter` / `NextReader` / `Close` |
| [streaming_test.go](./streaming_test.go) | **已提供** | 覆盖 DFA 全边界、`NextWriter` 精确分片序列、`NextReader` 插队 Ping 与 3B 短读、不等 `FIN=1` 的真 Fail-Fast 验收 |
| [HANDSON.md](./HANDSON.md) | **已提供** | 零依赖前置实操手册，逐字节观测增量 UTF-8 校验 |

> **为什么把 `UTF8ClassTable` 和 `UTF8StateTable` 放在 `protocol.go` 里？**
> 这两张表是 UTF-8 编码标准的纯数学查表（类似密码学里的 S-Box），手抄 364 个数字毫无教学价值；把表提供出来，你的精力就能 100% 聚焦在“如何驱动状态机、如何区分中间态与截断态、如何将其嵌入流式 `NextReader` 实现 Fail-Fast”。

---

## 六、接口契约、设计缘由与思考脚手架（无伪代码剧透）

### 6.1 `UTF8Validator`（[utf8.go](./utf8.go)）

- **设计缘由**：独立封装为零分配、可复用的值状态机，既能单独跑单元测试覆盖所有 RFC 3629 畸形编码，又能直接嵌入 `StreamConn` 的文本读流路径。
- **接口契约与不变量**：
  - `Feed(p)`：逐字节按 `UTF8StateTable[state + UTF8ClassTable[b]]` 推进；一旦进入 `UTF8Reject` 立即提前返回 `false`；此后若继续调用 `Feed` 仍返回 `false`（直到调用 `Reset()`）。
  - `Valid()`：仅当当前状态等于 `UTF8Accept` 时返回 `true`。
  - `Reset()`：恢复为 `UTF8Accept`。

### 6.2 `(*StreamConn).NextWriter(op lab01_framing.Opcode) (io.WriteCloser, error)`

- **设计缘由**：将分片决策收敛在库内部，让上层业务可以直接对接标准库 `io.Copy`、`json.NewEncoder(w)`、`gzip.NewWriter(w)` 等一切 `io.Writer` 生态。
- **接口契约与不变量**：
  - 仅接受 `OpText` 或 `OpBinary`（否则 `ErrInvalidMessageType`）；已关闭返回 `ErrConnClosed`；前一个 writer 未关闭返回 `ErrWriterActive`。
  - `Write(p)` 写入缓冲，**只有当还有后续数据或超过 `WriteBufSize` 时**才冲刷 `FIN=0` 分片（思考：为什么刚好写满 `WriteBufSize` 时有两种常见策略——立刻发 `FIN=0` vs 等下一字节到来再发？对比看 `TestStreamConn_NextWriterAutoFragments` 里的 `200 = 64+64+64+8`！）。
  - `Close()` 必须幂等，冲刷剩余字节并置 `FIN=1`，释放活跃 writer 占坑。
- **思考脚手架**：
  1. 如果用户一次 `w.Write(p)` 传入了 10 KB 数据，而 `WriteBufSize` 只有 64 字节，你是先拷贝进 64B 缓冲再循环发，还是直接切片分块发？
  2. 如果用户把 64 字节的数据刚好写满 `WriteBufSize=64` 然后立刻调用 `w.Close()`，你的设计是发出 1 个 `FIN=1 (64B)` 帧，还是 1 个 `FIN=0 (64B)` + 1 个 `FIN=1 (0B)` 帧？两种都符合 RFC 6455，哪一种更省帧头？

### 6.3 `(*StreamConn).NextReader() (lab01_framing.Opcode, io.Reader, error)`

- **设计缘由**：让接收端不必等整条大消息到齐才能开始处理（例如边收边写磁盘或边收边做流式 JSON 解码），同时做到真正的 Fail-Fast UTF-8。
- **接口契约与不变量**：
  - 阻塞直到收到下一条数据消息的首帧（期间透明处理所有控制帧 `Ping`/`Pong`/`Close`）。
  - **首帧即时校验**：若是 `OpText`，在收到首帧时就可以立刻喂入 `UTF8Validator`（遇到非法 UTF-8 立刻发 `Close(1007)` 返回 `ErrInvalidUTF8`，绝不傻等 `FIN=1`！）；若首帧就是 `FIN=1`，还需校验 `Valid()`。
  - 返回的 `io.Reader` 支持任意小缓冲 `Read(p)`：排空当前帧剩余字节后，若 `FIN==false` 则继续拉取下一帧（期间继续透明处理插队的控制帧、累加校验 `ReadLimit`、增量喂入 `UTF8Validator`），直到 `FIN==true` 且全部字节交付完毕后返回 `io.EOF` 并释放活跃 reader 状态。
- **思考脚手架**：
  - 在 `TestStreamConn_FailFastUTF8WithoutWaitingForFIN` 中，为什么必须在**读完当前分片后立刻喂 DFA**，而不是等调用方下一次 `r.Read()` 拉下一帧时才验？如果 `NextReader()` 在拿到首帧时就直接校验首帧 UTF-8，或者在 `r.Read()` 读到首帧字节时立刻校验，两者对调用方有什么区别？

---

## 七、测试分层、验收命令与调试手册

| 测试函数 | 验证的核心能力 |
| :--- | :--- |
| `TestUTF8Validator_FailFastAndSplitRune` | 合法汉字/Emoji 单字节拆喂、截断检测、5 类经典 RFC 3629 非法序列立即拒绝 |
| `TestStreamConn_NextWriterAutoFragments` | `WriteBufSize=64` 自动切出 `64+64+64+8` 精确分片序列 + 空消息 `FIN=1 len=0` |
| `TestStreamConn_NextReaderInterleavedPingAndSplitUTF8` | 跨分片中文 + 中途插队 `Ping` 自动回 `Pong` + 3 字节小缓冲流式读 |
| `TestStreamConn_FailFastUTF8WithoutWaitingForFIN` | 发送 `FIN=0` 非法首片后故意永不发尾片，验证 1 秒内立刻 `Close(1007)` + `ErrInvalidUTF8` |

```bash
go test -race -v ./websocket/lab05_streaming/...
```

---

## 八、工程权衡与主流生产库对照

- **`gorilla/websocket`**：`NextWriter` 采用固定大小缓冲（默认 4 KB），每次缓冲满发出 `FIN=0` 分片；`NextReader` 返回的 `io.Reader` 每次只在必要时读下一帧头部，天然支持 `io.Copy`。
- **`coder/websocket`**：在流式 `Reader`/`Writer` 上进一步结合 `context.Context` 取消机制，并支持在流式读写之上无缝叠加 `permessage-deflate` 压缩（正是下一章 Lab 6！）。

---

## 九、深度思考题

1. **在 `NextReader` 中，如果上层业务只读了前 100 字节就决定放弃这条大消息，直接再次调用 `NextReader()` 会发生什么？**（对比 `gorilla/websocket` 的做法：它会自动替你把上一条消息剩下的分片全部 `io.Copy(io.Discard, prevReader)` 排空，还是直接报错？各有什么利弊？）
2. **为什么 Bjoern Hoehrmann 的 UTF-8 DFA 只需要 1 个 `uint8` 变量和 364 字节常量表，就能完整覆盖 RFC 3629 的所有非法编码（过长编码、UTF-16 代理项、超出 `U+10FFFF`）？** 如果把它改成查表 + 无分支循环，对 CPU 分支预测器（Branch Predictor）有什么巨大好处？
