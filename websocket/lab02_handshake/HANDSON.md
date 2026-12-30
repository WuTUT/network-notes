# Lab 2 前置实操手册：亲眼观测 HTTP Upgrade 握手与「预读字节丢失」陷阱

> **实操定位**：纯本地、零外部依赖，5 分钟亲手跑通两个实验——先用纯标准库复现 RFC 6455 §4.2.2 暗号计算，再用 35 行 Go/Python 演示「`bufio.Reader` 偷吃抢跑帧」这个生产级经典 Bug。

---

## 实验 1：手动验算 RFC 6455 §1.3 的 `Sec-WebSocket-Accept` 暗号

### ① 我们在做什么
用标准库对 RFC 6455 官方示例 Key `dGhlIHNhbXBsZSBub25jZQ==` 执行「拼接 Magic GUID → SHA-1 → Base64」，同时验证 Base64 解码后的原始字节长度。

### ② 为什么这么做
新手实现 `ComputeAcceptKey` 时最容易踩的坑是**先把 Key 做 Base64 解码再去拼接 GUID**——注意 RFC 6455 规定的是直接拿**Base64 字符串本身**（ASCII 文本）拼接 GUID 后算 SHA-1！

### ③ 怎么操作

```bash
python3 -c '
import base64, hashlib

KEY = "dGhlIHNhbXBsZSBub25jZQ=="
GUID = "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"

raw_nonce = base64.b64decode(KEY)
print(f"Key Base64 解码后长度 = {len(raw_nonce)} 字节, 内容 = {raw_nonce!r}")

digest = hashlib.sha1((KEY + GUID).encode("ascii")).digest()
accept = base64.b64encode(digest).decode("ascii")
print(f"SHA-1 (Hex)           = {digest.hex()}")
print(f"Sec-WebSocket-Accept  = {accept}")
assert accept == "s3pPLMBiTxaQ9kYGzzhZRbK+xOo="
print("✅ 与 RFC 6455 §1.3 官方测试向量完全一致！")
'
```

### ④ 你应该看到什么 & 怎么看懂输出

```text
Key Base64 解码后长度 = 16 字节, 内容 = b'the sample nonce'
SHA-1 (Hex)           = b37a4f2cc0624f1690f64606cf385945b2bec4ea
Sec-WebSocket-Accept  = s3pPLMBiTxaQ9kYGzzhZRbK+xOo=
✅ 与 RFC 6455 §1.3 官方测试向量完全一致！
```

---

## 实验 2：亲眼复现 `bufio.Reader` 预读吞字节陷阱

### ① 我们在做什么
模拟一个客户端在同一次 `Write` 里把「HTTP Upgrade 请求 + 第 1 帧 WebSocket 载荷」合并发出，观察当服务端用 `bufio.Reader` 读完 HTTP 头后，如果直接丢弃 `bufio.Reader` 去读裸 `conn`，抢跑帧会发生什么。

### ② 为什么这么做
在 Go 的 `http.Hijacker.Hijack()` 返回 `(conn net.Conn, rw *bufio.ReadWriter, err error)` 时，几乎所有初学者都会下意识写出 `conn, _, err := hj.Hijack()` 把 `rw` 扔掉！亲眼看一次数据凭空消失，你就会永远记住为什么要包装无损连接。

### ③ 怎么操作

```bash
python3 -c '
import io

# 模拟 TCP 流里同时到达了 HTTP 响应头和紧随其后的首帧 WebSocket 字节
wire = b"HTTP/1.1 101 Switching Protocols\r\nUpgrade: websocket\r\n\r\n\x81\x05Hello"
raw_stream = io.BytesIO(wire)

# BufferedReader 一次会贪婪地从底层流预读一大块（例如 4096 字节）到内存缓冲
buf_reader = io.BufferedReader(raw_stream, buffer_size=4096)

# 逐行读取 HTTP 头，直到空行 \r\n
while True:
    line = buf_reader.readline()
    if line == b"\r\n":
        break

print("错误做法：扔掉 buf_reader，直接读底层 raw_stream ->", raw_stream.read())
print("正确做法：继续从 buf_reader 读出预读缓冲里的字节  ->", buf_reader.read())
'
```

### ④ 你应该看到什么 & 怎么看懂输出

```text
错误做法：扔掉 buf_reader，直接读底层 raw_stream -> b''
正确做法：继续从 buf_reader 读出预读缓冲里的字节  -> b'\x81\x05Hello'
```

重点观察：底层 `raw_stream` 已经被 `buf_reader` 抽干，直接读它得到 `b''`（在真实 TCP 上则会永远卡死阻塞等待下一个永远不会来的包！）。因此无论是服务端 `Hijack()` 还是客户端 `http.ReadResponse(br, req)`，**都必须把 `br` 中残留的缓冲字节无缝拼接回返回的 `net.Conn`**！
