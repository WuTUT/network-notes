# RFC 6455 WebSocket 协议栈（Lab 1 ~ Lab 5）Code Review 问题清单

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

## 五、Lab 5（[`lab05_streaming/stream_conn.go`](lab05_streaming/stream_conn.go)、[`reader.go`](lab05_streaming/reader.go) & [`writer.go`](lab05_streaming/writer.go)）

### 1. 首帧/续片状态机未合并与子对象生命周期错位导致结构混乱与漏清理
- **问题表现**：
  - `NextReader()` 先用一堆局部变量（`validator`、`readCnt`）校验完首帧，最后才构造 `streamReader`；而 `streamReader.Read()` 又对着结构体字段再写一遍几乎相同的 `ReadLimit` + `UTF-8 Feed/Valid` + 装载逻辑。对象创建时机太晚制造了视觉障眼法，导致同一套校验逻辑复制粘贴、在多处 `return` 分支里手写 9 遍 `hasReader.Store(false)` 且仍有遗漏。
  - 子对象未维护自身生命周期状态（`sw.closed` / `sr.done`），转而去读/写父对象的全局令牌（`stream.hasWriter` / `stream.hasReader`）：当旧 `w1`/`r1` 结束后又开启新 `w2`/`r2` 时，误操作旧对象会绕过关闭检查（踩 `writebuf == nil` 死循环）或误释放新对象的活跃锁。
- **修复与抽象心法**：
  - 提前构造零值对象 `sr := &streamReader{stream: c}`，把“首帧校验”与“续片校验”的 100% 相同部分收拢进 `sr.acceptFrame(frame)`（仅将 Opcode 校验差异留在调用处）；
  - 为 `streamReader` / `streamWriteCloser` 各自补上 `done` / `closed` 字段，并通过幂等的 `sr.finish()` 与 `NextReader` 的 `succeeded` defer 兜底，确保父对象令牌只在“活跃→结束”的唯一跃迁时归还；
  - 将连接骨架、出站流、入站流拆分为 `stream_conn.go` / `writer.go` / `reader.go` 三个单向依赖文件。

### 2. 读路径边界 Bug 与底层 TCP `io.EOF` 语义混淆
- **空消息与 EOF 后再读跨界错吞**：`for len(sr.readbuf) == 0` 未先检查 `sr.fin` 与 `sr.done`，当收到空消息 `[FIN=1, len=0]` 或读完 `EOF` 后再次调 `Read()` 时，会直接调 `nextDataFrame()` 把下一条消息吞进来。
- **分片中途断链被吞成正常 `io.EOF`（底层 TCP `io.EOF` 机制）**：
  - 在 Unix/Linux“一切皆文件”约定下，TCP Socket 与普通文件一样：当对端调用 `Close()` 发送 TCP `FIN` 且本端把内核接收缓冲区读空后，下一次 `read()` 返回 `0`，Go `net.Conn.Read()` 将其翻译为 `0, io.EOF`（只有对端发 `RST` 才返回 `ECONNRESET`，本端关闭才返回 `net.ErrClosed`）。
  - 当对端发完 `FIN=0` 的首片就直接关闭 TCP 连接时，`Framer.ReadFrame()` 在两帧边界上读帧头第 1 字节遇到的是 `io.EOF`（而非单帧内截断的 `io.ErrUnexpectedEOF`）。
  - 在 Go `io.Reader` 契约里，返回 `io.EOF` 代表“当前消息已完整正常结束”（`io.ReadAll` 会返回 `err == nil`）。因此在 `streamReader.Read` 尚未等到 `sr.fin == true` 时遇到底层 `io.EOF`，**必须将其升级为 `io.ErrUnexpectedEOF`**；遇到 `*lab03_conn.CloseError` 也应直接透传，不得改写为 `io.EOF`。
  - **不变量**：`streamReader.Read` 只有在 `sr.fin == true && len(sr.readbuf) == 0` 时才能返回 `io.EOF`。
