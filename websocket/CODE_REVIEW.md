# RFC 6455 WebSocket 协议栈（Lab 1 ~ Lab 8）Code Review 问题清单

---

## 一、Lab 1（[`lab01_framing/framer.go`](lab01_framing/framer.go)）

### 1. 服务端无用预分配 1 MiB `maskbuf`，高并发下严重放大内存（[`framer.go#L33-L37`](lab01_framing/framer.go#L33-L37)）
```go
if cfg.Role == RoleServer && r != nil {
	framer.maskbuf = make([]byte, cfg.MaxPayloadSize) // 默认 1 MiB！
}
```
- **问题**：`RoleServer` 在 `ReadFrame()` 里已经对新分配的 `payload` 做了原地解掩码（`MaskBytes(maskKey, payload, payload)`），全程没有用到 `f.maskbuf`，每条服务端连接白白浪费 1 MiB 内存（10,000 条连接 = 10 GB）。
- **同样适用于客户端**：`RoleClient` 构造时直接预分配 1 MiB `maskbuf` 也过重，更适合按需分配或分块掩码写出。

### 2. `MaskBytes` 按 `dst` 长度遍历存在越界 Panic 风险（[`framer.go#L214`](lab01_framing/framer.go#L214)）
```go
func MaskBytes(key [4]byte, dst, src []byte) {
	for i := range dst { // 若 len(dst) > len(src)，src[i] 会 index out of range panic！
		dst[i] = src[i] ^ (key[i%4])
	}
}
```
- **修复**：改为 `for i := range src`（契约保证 `len(dst) >= len(src)`）。

### 3. `MaskSource.Read` 未用 `io.ReadFull`（[`framer.go#L148`](lab01_framing/framer.go#L148)）
- `f.cfg.MaskSource.Read(maskKey[:])` 不保证单次读满 4 字节，短读时后半段密钥会静默为 `0`。应改为 `io.ReadFull(f.cfg.MaskSource, maskKey[:])`。

### 4. 非 EOF 底层 I/O 错误被改写为 `io.ErrUnexpectedEOF`（[`framer.go#L72-L120`](lab01_framing/framer.go#L72-L120)）
- 读扩展长度、掩码密钥和载荷时，若底层返回超时或连接重置等非 EOF 错误，被一律改写为 `io.ErrUnexpectedEOF`。应仅在 `errors.Is(err, io.EOF)` 时转换为 `io.ErrUnexpectedEOF`，其他底层错误原样透传。

---

## 二、Lab 2（[`lab02_handshake/handshake.go`](lab02_handshake/handshake.go)）

### 1. `Dial` 两处漏检 `err` 存在空指针 Panic + 多条错误路径泄漏 TCP 连接（[`handshake.go#L163-L219`](lab02_handshake/handshake.go#L163-L219)）
```go
conn, err := dialer.DialContext(ctx, "tcp", u.Host) // err 被下一行覆盖，未检查
req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
...
resp, err := http.ReadResponse(br, req) // err 未检查，网络中断时下一行 resp.StatusCode 直接 panic
if resp.StatusCode != http.StatusSwitchingProtocols { ... }
```
- TCP 拨号失败或读取响应失败时会直接 nil pointer panic；
- `conn` 拨通后的所有失败返回路径都未关闭 `conn`，造成 FD 泄漏。

### 2. `Dial` 缺少部分协议与配置完整性校验（[`handshake.go#L179-L219`](lab02_handshake/handshake.go#L179-L219)）
- 未将 `d.Header` 合并进 `req.Header`；
- 收到 `101` 时未校验响应头 `Upgrade: websocket` 与 `Connection: Upgrade`；
- `len(d.Subprotocols) == 0` 时发送了空的 `Sec-WebSocket-Protocol` 头，且未拦截服务端擅自返回未请求子协议的情况；
- `HandshakeTimeout` 未通过 `conn.SetDeadline` 覆盖握手读写阶段（成功后需清除 deadline）。

### 3. `Upgrade` 三个边界问题（[`handshake.go#L83-L144`](lab02_handshake/handshake.go#L83-L144)）
- [`handshake.go#L83`](lab02_handshake/handshake.go#L83)：`origin, _ := url.Parse(rawOrigin)` 忽略 `err`，畸形 `Origin` 可能导致 `origin == nil` panic；
- [`handshake.go#L97-L99`](lab02_handshake/handshake.go#L97-L99)：校验 `Connection` / `Upgrade` 失败时漏写 `w.WriteHeader(http.StatusBadRequest)`；
- [`handshake.go#L134-L144`](lab02_handshake/handshake.go#L134-L144)：在 `Hijack()` 之前调用 `w.WriteHeader(101)`，导致 `Hijack()` 失败时再写 `500` 无效；应先 `Hijack()`，再向 `rw` 写入完整 `101` 响应并 `rw.Flush()`；
- [`handshake.go#L190`](lab02_handshake/handshake.go#L190)：残留 `fmt.Printf` 调试输出。

---

## 三、Lab 3（[`lab03_conn/conn.go`](lab03_conn/conn.go)）

### 1. `ReadMessage` 将 `io.EOF` 与底层断开一概误判为 `ErrProtocol`（[`conn.go#L134-L143`](lab03_conn/conn.go#L134-L143)）
- 底层 `ReadFrame()` 返回的 `io.EOF`、`io.ErrUnexpectedEOF` 或本地关闭引发的 `net.ErrClosed` 都被改写为 `ErrProtocol` 并触发 `c.Close(CloseProtocolError, "")`。
- **修复**：仅对帧层明确的协议违规错误发 `Close(1002)` 并返回 `ErrProtocol`；对 `io.EOF` 及底层网络断开错误直接透传。

### 2. 空载荷 Close 帧本地状态码应为 `CloseNoStatusReceived(1005)`（[`conn.go#L61-L63`](lab03_conn/conn.go#L61-L63)）
- 收到 0 字节载荷的 Close 帧时，回发线上帧用 `CloseNormalClosure(1000)`，但返回给本地调用方的 `*CloseError` 应为 `&CloseError{Code: CloseNoStatusReceived}`。

### 3. `SetReadLimit` / `SetPongHandler` 并发竞争与单帧上限遗漏（[`conn.go#L152-L185`](lab03_conn/conn.go#L152-L185), [`conn.go#L279-L286`](lab03_conn/conn.go#L279-L286)）
- 运行期间并发调用 `SetReadLimit` / `SetPongHandler` 与 `ReadMessage` 读写 `c.cfg` 存在数据竞争；
- 单帧完整消息分支未校验 `int64(len(frame.Payload)) > readLimit`，运行时调小 `ReadLimit` 后可能被绕过。

### 4. `safeWriteFrame` 双检窗口 & `WriteFragmented` 空尾帧（[`conn.go#L195-L222`](lab03_conn/conn.go#L195-L222)）
- `safeWriteFrame` 仅在获取 `frameLock` 前检查 `c.connClosed.Load()`，加锁后未做二次检查，存在在 `Close` 帧之后写出数据帧的并发窗口；
- `WriteFragmented` 使用 `len(payload) < fragmentSize`，当 `len(payload) == fragmentSize` 时会多发一个 0 字节 `Continuation` 尾帧，应改为 `<= fragmentSize`。

---

## 四、Lab 4（[`lab04_concurrency/peer.go`](lab04_concurrency/peer.go) & [`stream.go`](lab04_concurrency/stream.go)）

### 1. `Peer` 漏判 `OnMessage == nil` 且未触发 `OnClose` 回调（[`peer.go#L55`](lab04_concurrency/peer.go#L55), [`peer.go#L166-L174`](lab04_concurrency/peer.go#L166-L174)）
- `cfg.OnMessage == nil` 时收到消息会直接 nil pointer panic；
- `PeerConfig.OnClose` 在 `stopAll()` 收敛退出时从未被调用（应在 `wg.Wait()` 后、`close(doneCh)` 前触发一次）。

### 2. `BinaryStream.Read` 吞掉异常错误、空二进制帧返回 `(0, nil)` 与 `Write` 失败返回值（[`stream.go#L27-L51`](lab04_concurrency/stream.go#L27-L51)）
- `ReadMessage()` 返回协议错误或网络异常错误时被一律吞成了 `io.EOF`，应仅对 `io.EOF` 与 `*lab03_conn.CloseError` 映射为 `io.EOF`；
- `if len(s.readbuf) == 0` 应改为 `for len(s.readbuf) == 0`，避免收到 0 字节 `OpBinary` 帧时返回 `(0, nil)`（且 `OpText` 报错时不应将文本载荷残留进 `s.readbuf`）；
- `Write` 写入失败时按 `io.Writer` 契约应返回 `(0, err)` 而非 `(n, err)`。

### 3. 残留调试打印
- [`peer.go`](lab04_concurrency/peer.go) 中残留多处 `fmt.Printf` 调试输出，应移除。

---

## 五、Lab 5（流式读写状态机与底层 EOF 语义）

### 1. 状态机未合并：对象创建太晚导致的“视觉障眼法”

写“初始化第 1 步 + 循环后续 N 步”的流式状态机时，最容易踩的坑是**按时间顺序写代码**：
- 初始化阶段先用一堆局部变量把第 1 帧校验完，最后才 `new` 出状态对象；
- 后续阶段直接修改已存在对象的字段。

因为一边是局部变量、一边是结构体字段，视觉上长得不一样，大脑很难发现它们干的是同一件事——结果就是**校验逻辑复制粘贴、清理代码散落在每个 `return` 分支里、改一漏一**。

**通用解法（类似链表的 Dummy Head）**：
1. **先把零值空壳对象造出来**：让“第 1 步”退化成“从零值开始的第 0→1 次状态推进”，首步和后续步骤瞬间同构，公共校验与状态更新自然合并成一个单一推进方法。
2. **子对象自己管自己的生命周期**：不要借用父对象的全局并发标记来判断自己是否已结束（否则新旧子对象交替时会互相误杀）；子对象维护自己的结束标记，只在“活跃 → 结束”的那唯一一次跃迁里归还父对象令牌。

---

### 2. 底层 `net.Conn` 的 `io.EOF` 语义与应用层消息截断

在 Unix/Linux **“一切皆文件”** 的设计下，TCP Socket 和普通文件的 `read()` 约定完全一致：

| 底层发生了什么 | `net.Conn.Read` 返回什么 |
| :--- | :--- |
| 对端正常关闭（发送 **TCP `FIN`**），且本端内核接收缓冲区已读空 | **`0, io.EOF`**（与文件读到末尾完全一致） |
| 对端强制重置（发送 **TCP `RST`**） | **`ECONNRESET`**（`connection reset by peer`） |
| 本端自己关闭连接，另一协程仍在读 | **`net.ErrClosed`** |
| 触发读超时 | **`os.ErrDeadlineExceeded`** |

**核心陷阱**：TCP 只是一条无边界字节流，它只知道“对端发 `FIN` 了，后面再也没有字节了”，**根本不知道应用层的一条多片消息有没有发完**。

- 在 Go 的 `io.Reader` 契约里，返回 `io.EOF` 代表**“当前消息已完整、正常地读到结尾”**（`io.ReadAll` 收到 `io.EOF` 会返回 `err == nil`）。
- 如果对端发完非尾片后直接关闭 TCP 连接，底层在帧边界上返回的是 `io.EOF`。协议层绝不能把它原样透传成 `io.EOF` 欺骗上层，而必须根据“尚未收到消息结束标记”的事实，**主动升级为 `io.ErrUnexpectedEOF`**。
- **核心不变量**：流式 Reader **只有**在确认收到消息结束标记且缓冲已读空时，才能返回 `io.EOF`；其他任何中途断流或对端关闭错误，都必须作为非正常错误向上传递。

---

## 六、Lab 8（[`lab08_perf`](lab08_perf)：逃逸分析、`gcflags="-m"` 过滤与零分配帧编解码）

### 1. 总结：Lab 1 `Framer` vs Lab 8 `PooledFramer`

| 维度 | Lab 1 `Framer` | Lab 8 `PooledFramer` |
| :--- | :--- | :--- |
| **帧头 / `maskKey` 缓冲** | 局部数组（`hdf`/`payload1`/`maskKey`/`hdr`）→ 每次传给接口都逃逸到堆 | 结构体字段 `readBuf [14]byte` → **0 逃逸** |
| **大/中帧写入路径** | `make` 临时切片 + `net.Buffers.WriteTo`（额外拖 `hdr`/`bufs` 逃逸） | `sync.Pool` 借出 `*[]byte` 拼单块缓冲 + 单次 `Write` → **0 allocs** |
| **掩码运算** | 逐字节 `MaskBytes`（~3.9–4.1 GB/s） | 64-bit 字长批处理 `MaskBytesFast`（~9.5–10.9 GB/s，实测 **~2.5–2.7×**） |
| **读载荷缓冲** | 每帧 `make([]byte, payloadLen)` | `ReadFrameInto(dst)` 复用调用方 `dst` → **0 allocs** |
| **实测 `Write576B` 基准** | `341.3 ns/op`、`1.69 GB/s`、`668 B/op`、**`5 allocs/op`** | **`65.30 ns/op`（快 5.2×）**、`8.82 GB/s`、**`0 B/op`、`0 allocs/op`** |

> **两个最值钱的微优化坑点**：
> 1. `MaskBytesFast` 不要用 `bytes.Repeat(key[:], 2)` 拼 8 字节 key（会触发 `8 B/op, 1 allocs/op`），直接用 `k32 := binary.NativeEndian.Uint32(key[:]); key64 := uint64(k32) | uint64(k32)<<32`。
> 2. `sync.Pool` 存切片缓冲时必须存 **指针 `*[]byte`** 而非 `[]byte` 值，否则 `Put(buf)` 装箱接口会白白多出 `1 alloc/op`。

---

### 2. 如何解读 `go build -gcflags="-m"` 输出

`go build -gcflags="-m" ./websocket/lab01_framing` 输出的是 Go 编译器的**内联（inlining）+ 逃逸分析（escape analysis）**报告。直接按 **4 类**看：

| 输出特征 | 含义 | 处理态度 |
| :--- | :--- | :--- |
| `can inline X` / `inlining call to X` | 函数够短，已展开到调用点，省掉调用开销 | 好消息，排坑时可忽略 |
| `X does not escape` | 变量/参数没漏出函数，留在栈上 | 好消息，零 GC 压力 |
| `moved to heap: X` / `X escapes to heap` | 原本在栈上的变量被挪到堆上（产生堆分配与 GC 压力） | **核心关注点！** 只盯热点函数 |
| `leaking param: r` / `leaking param content: f` | 参数本身或其内部字段被存进返回值或传给未知接口，可能拉长调用方变量寿命 | 构造函数（如 `NewFramer`）属正常；热点方法需留意 |

以 [`lab01_framing/framer.go`](lab01_framing/framer.go) 的真实逃逸为例：

- **正常逃逸（无需优化）**：`&Framer{...} escapes to heap`（构造函数返回指针，每连接只建 1 次）、`uint8(op) escapes to heap`（调试 `fmt.Sprintf` 装箱）。
- **高频热路径逃逸（Lab 8 重点消灭）**：
  - `hdf`、`payload1`、`maskKey`（`[2]byte` / `[8]byte` / `[4]byte`）：取了局部数组的切片传给 `io.Reader.Read`，接口底层实现编译期未知，编译器保守挪到堆上。
  - `hdr`（`[14]byte`）和 `bufs`（`net.Buffers`）：`hdr[:hdrLen]` 塞进 `net.Buffers` 后调用 `bufs.WriteTo(f.w)`，其内部会调用 `io.Writer` 接口方法，导致 `hdr` 与 `bufs` 一起逃逸到堆上。
  - `make([]byte, payloadLen)`：长度是运行期变量，栈上放不下，且 `ReadFrame` 需将其返回给调用方。

---

### 3. 如何快速过滤想要的逃逸分析输出

`-gcflags="-m"` 默认输出很多内联噪声，且编译器诊断信息打印在 **`stderr`**，过滤前要记得用 `2>&1` 合并输出流：

```bash
# 1. 只看逃逸到堆的变量（过滤掉所有 can inline / inlining 噪声）
go build -gcflags="-m" ./websocket/lab01_framing 2>&1 | grep -E "escapes to heap|moved to heap"

# 2. 只看指定文件里的逃逸
go build -gcflags="-m" ./websocket/lab01_framing 2>&1 | grep "framer.go" | grep -E "escapes|moved to heap"

# 3. 追查“为什么”逃逸（-m=2 会打印更详细的逃逸链路和原因）
go build -gcflags="-m=2" ./websocket/lab01_framing 2>&1 | grep -A 3 "moved to heap: hdr"

# 4. 忽略已确认的正常文件/测试，确认热点包热路径 0 逃逸（配合 benchmem 双重验证）
go test -bench=BenchmarkFramer -benchmem ./websocket/lab08_perf
```

**排坑标准流程**：先用 `-benchmem` 发现异常的 `B/op` / `allocs/op` → 再用 `-gcflags="-m" ... 2>&1 | grep -E "escapes to heap|moved to heap"` 定位到具体行 → 不懂原因时升级到 `-m=2` 看完整逃逸链。
