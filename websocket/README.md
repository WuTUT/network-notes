# 实时 Web 通信与 WebSocket 专题

> **专题定位**：从计算机网络第一性原理出发，先通过**前置学习与演进演示**（第一性原理、RFC 阅读法、RFC 6202 长轮询/流式传输、WHATWG SSE 大模型流式输出）彻底建立直觉，再进入 **8 个由底向上的 RFC 6455 / 7692 WebSocket 编程 Lab（Lab 1 ~ Lab 8）**，从核心协议栈一路深入流式零拷贝、压缩扩展与防炸弹、多房间广播网关与字长/池化性能压榨。  
> 返回仓库总览：[计算机网络动手笔记](../README.md) · Lab 1~5 复盘：[Code Review 问题清单](CODE_REVIEW.md)

---

## 一、前置学习项（`prereq/`，非编程 Lab）

| 前置项 | 目录 / 文档 | 核心内容 | 状态 |
| :--- | :--- | :--- | :--- |
| **前置精读 1** | [`prereq/websocket_first_principles.md`](prereq/websocket_first_principles.md) | 第一性原理拆解 WebSocket 8 大核心模块、字节级全链路追踪、安全防线与网关/CDN 转发兼容 | **✅ 已完成** |
| **前置精读 2** | [`prereq/how_to_read_rfc_with_rfc6455.md`](prereq/how_to_read_rfc_with_rfc6455.md) | 以 RFC 6455 为样本，掌握 ABNF、MUST/SHOULD 关键字与高效阅读 IETF RFC 规范的方法论 | **✅ 已完成** |
| **前置演示 1** | [`prereq/rfc6202/`](prereq/rfc6202/README.md) | RFC 6202 深度图解与 Go 演示：`long_polling.go`（长轮询挂起、超时与空窗期补发）、`streaming.go`（`Transfer-Encoding: chunked` + `Flush` + 缓冲代理惨案模拟） | **✅ 已完成** |
| **前置演示 2** | [`prereq/sse/`](prereq/sse/README.md) | WHATWG §9.2 SSE 协议规范与 Go 大模型流式输出演示：`protocol.go`、`server.go`、`client.go`（`Last-Event-ID` 断点续传、`204` 停连与取消止损） | **✅ 已完成** |

---

## 二、RFC 6455 核心协议栈实验（Lab 1 ~ Lab 4）

| Lab | 目录 | 核心内容与包含文件 | 状态 |
| :--- | :--- | :--- | :--- |
| **Lab 1** | [`lab01_framing/`](lab01_framing/README.md) | **RFC 6455 §5 二进制帧编解码与掩码引擎**：2~14B 变长头、三档大端长度与最小编码、非对称 XOR 掩码与不可变契约、Autobahn 违规与 OOM DoS 防御（含 [`HANDSON.md`](lab01_framing/HANDSON.md)） | **✅ 已完成** |
| **Lab 2** | [`lab02_handshake/`](lab02_handshake/README.md) | **RFC 6455 §4 & §10 HTTP/1.1 Upgrade 握手引擎**：`Upgrader` / `Dialer` 双端实现、SHA-1 + Magic GUID、`Origin` 防 CSWSH、多 token `Connection` 头、子协议协商与无损 `Hijack` 预读接管（含 [`HANDSON.md`](lab02_handshake/HANDSON.md)） | **✅ 已完成** |
| **Lab 3** | [`lab03_conn/`](lab03_conn/README.md) | **RFC 6455 会话状态机（`Conn`）**：多帧分片重组与 `ReadLimit` 防 OOM、跨分片 UTF-8 校验、控制帧插队快车道（自动回 `Pong`）与优雅关闭握手 FSM（含 [`HANDSON.md`](lab03_conn/HANDSON.md)） | **✅ 已完成** |
| **Lab 4** | [`lab04_concurrency/`](lab04_concurrency/README.md) | **全双工并发模型、背压、心跳与字节流隧道**：独立读写泵、有界发送队列隔离慢消费者（`ErrSlowConsumer`）、`Ping/Pong` 黑洞检测与零协程泄漏停机、`BinaryStream`（`io.ReadWriteCloser`）适配（含 [`HANDSON.md`](lab04_concurrency/HANDSON.md)） | **✅ 已完成** |

---

## 三、进阶协议扩展、广播网关与性能压榨实验（Lab 5 ~ Lab 8）

| Lab | 目录 | 核心内容与包含文件 | 状态 |
| :--- | :--- | :--- | :--- |
| **Lab 5** | [`lab05_streaming/`](lab05_streaming/README.md) | **流式零拷贝 API 与 Fail-Fast UTF-8 DFA**：`NextWriter`（固定缓冲自动分片）、`NextReader`（流式消费 + 插队控制帧）与 Bjoern Hoehrmann UTF-8 DFA 实时首错拦截（含 [`HANDSON.md`](lab05_streaming/HANDSON.md)） | **✅ 已完成** |
| **Lab 6** | [`lab06_compression/`](lab06_compression/README.md) | **RFC 7692 压缩扩展（`permessage-deflate`）**：握手扩展参数解析与协商、Raw DEFLATE + 剥离/补回 `0x00 0x00 0xFF 0xFF`、`RSV1` 控制帧禁压与 Zip Bomb 解压炸弹防御（含 [`HANDSON.md`](lab06_compression/HANDSON.md)） | **📝 实验就绪** |
| **Lab 7** | [`lab07_hub/`](lab07_hub/README.md) | **多房间发布-订阅广播网关、抗惊群重连与优雅停服**：`Hub`（锁外扇出、慢消费者自动摘除、空房间清理、Drain 批量 `1001`）与 `Backoff`（指数退避 + Jitter 削峰）（含 [`HANDSON.md`](lab07_hub/HANDSON.md)） | **📝 实验就绪** |
| **Lab 8** | [`lab08_perf/`](lab08_perf/README.md) | **高性能压榨与 Benchmark 实战**：64-bit SWAR 字长 XOR 掩码（`MaskBytesFast`）、`sync.Pool` 指针复用与 `ReadFrameInto` 热路径 `0 allocs/op` 及 A/B 基准对比（含 [`HANDSON.md`](lab08_perf/HANDSON.md)） | **📝 实验就绪** |

---

## 运行测试

```bash
# 按 Lab 独立验收（推荐开启 -race 检测并发数据竞争）
go test -race -v ./websocket/lab01_framing/...
go test -race -v ./websocket/lab02_handshake/...
go test -race -v ./websocket/lab03_conn/...
go test -race -v ./websocket/lab04_concurrency/...
go test -race -v ./websocket/lab05_streaming/...
go test -race -v ./websocket/lab06_compression/...
go test -race -v ./websocket/lab07_hub/...

# Lab 8 零分配断言与 A/B 性能基准
go test -v ./websocket/lab08_perf/...
go test -bench=. -benchmem ./websocket/lab08_perf/...
```
