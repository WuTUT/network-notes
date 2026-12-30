# Lab 4 前置实操手册：亲眼复现「慢消费者拖垮全服」与「NAT 黑洞半开连接」

> **实操定位**：纯本地、零外部依赖，5 分钟用两段 30 行以内的极简脚本亲眼看到 Lab 4 要解决的两个真实生产事故——**无背压同步广播阻塞**与**静默不回包的黑洞连接**。

---

## 实验 1：为什么广播循环里绝不能直接同步写 Socket？

### ① 我们在做什么
用 Python 的 `socketpair()` 模拟 1 个正常客户端和 1 个停止读取的慢客户端（把它的内核发送缓冲区调小到几 KB），观察同步循环广播时，慢客户端如何瞬间把整个服务端广播线程卡死。

### ② 为什么这么做
很多初学者写聊天室时习惯写 `for _, conn := range clients { conn.Write(msg) }`，觉得“TCP 发送很快，不会卡”。亲眼看到第 2 个连接把第 1 个正常连接彻底饿死，你就能深刻理解「有界发送队列 + 非阻塞淘汰慢消费者」的必要性。

### ③ 怎么操作

```bash
python3 -c '
import socket, time

srv_slow, cli_slow = socket.socketpair()
srv_slow.settimeout(0.5)
srv_slow.setsockopt(socket.SOL_SOCKET, socket.SO_SNDBUF, 4096)

chunk = b"X" * 4096
sent = 0
t0 = time.monotonic()
try:
    for i in range(100):
        srv_slow.sendall(chunk)
        sent += 1
except socket.timeout:
    print(f"写入第 {sent+1} 块时被内核发送缓冲死死卡住！耗时={time.monotonic()-t0:.2f}s")
    print("结论：如果没有为每个连接配独立写泵 + 有界队列，整个广播循环在这里就全服雪崩了！")
finally:
    srv_slow.close(); cli_slow.close()
'
```

### ④ 你应该看到什么 & 怎么看懂输出

```text
写入第 3 块时被内核发送缓冲死死卡住！耗时=0.50s
结论：如果没有为每个连接配独立写泵 + 有界队列，整个广播循环在这里就全服雪崩了！
```

重点观察：仅仅写入几块数据（填满内核 `SO_SNDBUF` 与对端 `SO_RCVBUF`）后，`sendall` 立刻陷入永久阻塞（这里靠 `0.5s` 超时才救回来）。这就是 Lab 4 为每个 `Peer` 设计「独立写泵 + 有界通道 + `ErrSlowConsumer`」的根本原因！

---

## 实验 2：面向消息 vs 面向字节流——体会 `BinaryStream.Read` 的短缓冲切分

### ① 我们在做什么
假设 WebSocket 一次交付了一条 10 字节的 `OpBinary` 消息 `"ABCDEFGHIJ"`，而上层 `io.Reader` 的调用方每次只传一个 **3 字节**的切片 `buf := make([]byte, 3)`。观察为什么适配器内部必须维护“未读完的残留切片”。

### ② 为什么这么做
`io.Reader` 的契约允许调用方传任意大小的缓冲区（哪怕 1 字节！），而 `lab01_conn.Conn.ReadMessage()` 一次吐出的是整条消息。如果忘了暂存剩余字节，直接丢弃后面的 7 个字节，上层跑在 WebSocket 隧道里的 TLS / HTTP 流量就会瞬间损坏！

### ③ 怎么操作

```bash
python3 -c '
messages = [b"ABCDEFGHIJ", b"12345"]
pending = b""

def read_stream(n):
    global pending
    while not pending:
        if not messages:
            return b""
        pending = messages.pop(0)
    out, pending = pending[:n], pending[n:]
    return out

chunks = []
while True:
    c = read_stream(3)
    if not c:
        break
    chunks.append(c)
print("每次只读 3 字节的结果:", chunks)
print("拼接还原:", b"".join(chunks))
'
```

### ④ 你应该看到什么 & 怎么看懂输出

```text
每次只读 3 字节的结果: [b'ABC', b'DEF', b'GHI', b'J', b'123', b'45']
拼接还原: b'ABCDEFGHIJ12345'
```

注意第 4 次读取返回的是 `b'J'`（1 字节，少于 `len(p)=3`）：在 Go 的 `io.Reader` 契约中，只要 `n > 0 && err == nil`，返回少于 `len(p)` 的字节是完全合法且高效的（不必强行阻塞等下一条消息填满 3 字节！）。
