# 实时 Web 通信与 WebSocket 专题

> **专题定位**：从计算机网络第一性原理出发，先通过**前置学习与演进演示**（第一性原理、RFC 阅读法、RFC 6202 长轮询/流式传输、WHATWG SSE 大模型流式输出）彻底建立直觉，再进入 **4 个由底向上的 RFC 6455 WebSocket 编程 Lab（Lab 1 ~ Lab 4）**，从零手写完整的全双工二进制协议栈。  
> 返回仓库总览：[计算机网络动手笔记](../README.md) · 全套实现复盘：[Code Review 文档](CODE_REVIEW.md)

---

## 一、前置学习项（`prereq/`，非编程 Lab）

| 前置项 | 目录 / 文档 | 核心内容 | 状态 |
| :--- | :--- | :--- | :--- |
| **前置精读 1** | [`prereq/websocket_first_principles.md`](prereq/websocket_first_principles.md) | 第一性原理拆解 WebSocket 8 大核心模块、字节级全链路追踪、安全防线与网关/CDN 转发兼容 | **✅ 已完成** |
| **前置精读 2** | [`prereq/how_to_read_rfc_with_rfc6455.md`](prereq/how_to_read_rfc_with_rfc6455.md) | 以 RFC 6455 为样本，掌握 ABNF、MUST/SHOULD 关键字与高效阅读 IETF RFC 规范的方法论 | **✅ 已完成** |
| **前置演示 1** | [`prereq/rfc6202/`](prereq/rfc6202/README.md) | RFC 6202 深度图解与 Go 演示：`long_polling.go`（长轮询挂起、超时与空窗期补发）、`streaming.go`（`Transfer-Encoding: chunked` + `Flush` + 缓冲代理惨案模拟） | **✅ 已完成** |
| **前置演示 2** | [`prereq/sse/`](prereq/sse/README.md) | WHATWG §9.2 SSE 协议规范与 Go 大模型流式输出演示：`protocol.go`、`server.go`、`client.go`（`Last-Event-ID` 断点续传、`204` 停连与取消止损） | **✅ 已完成** |

---

## 二、RFC 6455 WebSocket 编程实验（Lab 1 ~ Lab 4）

| Lab | 目录 | 核心内容与包含文件 | 状态 |
| :--- | :--- | :--- | :--- |
| **Lab 1** | [`lab01_framing/`](lab01_framing/README.md) | **RFC 6455 §5 二进制帧编解码与掩码引擎**：2~14B 变长头、三档大端长度与最小编码、非对称 XOR 掩码与不可变契约、Autobahn 违规与 OOM DoS 防御（含 [`HANDSON.md`](lab01_framing/HANDSON.md)） | **✅ 已完成** |
| **Lab 2** | [`lab02_handshake/`](lab02_handshake/README.md) | **RFC 6455 §4 & §10 HTTP/1.1 Upgrade 握手引擎**：`Upgrader` / `Dialer` 双端实现、SHA-1 + Magic GUID、`Origin` 防 CSWSH、多 token `Connection` 头、子协议协商与无损 `Hijack` 预读接管（含 [`HANDSON.md`](lab02_handshake/HANDSON.md)） | **✅ 已完成** |
| **Lab 3** | [`lab03_conn/`](lab03_conn/README.md) | **RFC 6455 会话状态机（`Conn`）**：多帧分片重组与 `ReadLimit` 防 OOM、跨分片 UTF-8 校验、控制帧插队快车道（自动回 `Pong`）与优雅关闭握手 FSM（含 [`HANDSON.md`](lab03_conn/HANDSON.md)） | **✅ 已完成** |
| **Lab 4** | [`lab04_concurrency/`](lab04_concurrency/README.md) | **全双工并发模型、背压、心跳与字节流隧道**：独立读写泵、有界发送队列隔离慢消费者（`ErrSlowConsumer`）、`Ping/Pong` 黑洞检测与零协程泄漏停机、`BinaryStream`（`io.ReadWriteCloser`）适配（含 [`HANDSON.md`](lab04_concurrency/HANDSON.md)） | **✅ 已完成** |

---

## 运行测试

```bash
# 按 Lab 独立验收（务必开启 -race 检测并发数据竞争）
go test -race -v ./websocket/lab01_framing/...
go test -race -v ./websocket/lab02_handshake/...
go test -race -v ./websocket/lab03_conn/...
go test -race -v ./websocket/lab04_concurrency/...

# 运行前置演示与全部 WebSocket 实验测试
go test -race -v ./websocket/...
```
