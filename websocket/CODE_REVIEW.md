# RFC 6455 WebSocket 协议栈（Lab 1 ~ Lab 4）Code Review 问题清单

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
