# 实时 Web 通信与 WebSocket 专题（🚧 进行中）

> **专题定位**：从计算机网络第一性原理出发，沿着实时 Web 通信的演进路线——**短轮询 → HTTP Long Polling & Streaming（RFC 6202）→ 标准化单向推送 SSE（WHATWG）→ 全双工二进制协议 WebSocket（RFC 6455）**——逐层通过协议文档精读与 Go 动手实验彻底吃透底层机制。  
> 返回仓库总览：[计算机网络动手笔记](../README.md)

---

## 学习路线与当前进度

| 模块 | 目录 / 文档 | 核心内容与包含文件 | 状态 |
| :--- | :--- | :--- | :--- |
| **前置精读 1** | [`websocket_first_principles.md`](websocket_first_principles.md) | 第一性原理拆解 WebSocket 8 大核心模块、字节级全链路追踪、安全防线、网关/CDN 转发兼容与分阶段实验路线图 | **✅ 已完成** |
| **前置精读 2** | [`how_to_read_rfc_with_rfc6455.md`](how_to_read_rfc_with_rfc6455.md) | 以 RFC 6455 为样本，掌握 ABNF、MUST/SHOULD 关键字与高效阅读 IETF RFC 规范的方法论 | **✅ 已完成** |
| **Lab 1** | [`rfc6202/`](rfc6202/README.md) | RFC 6202 深度图解与 Go 实战：`long_polling.go`（长轮询挂起、超时与消息补发）、`streaming.go`（`Transfer-Encoding: chunked` 持续 `Flush` 流式推送）及 `rfc6202_test.go` | **✅ 已完成** |
| **Lab 2** | [`sse/`](sse/README.md) | WHATWG §9.2 SSE 协议规范与 Go 大模型流式输出：`protocol.go`（事件编解码）、`server.go`（多事件类型 + `id:` / `retry:` / `204` 停连）、`client.go`（`Last-Event-ID` 断点续传与取消生成）及 `sse_test.go` | **✅ 已完成** |
| **Lab 3+** | *(待展开)* | 从零手写 RFC 6455 WebSocket 协议栈（HTTP Upgrade 握手、二进制帧编解码与掩码、分片重组、控制帧状态机与全双工并发模型） | **🚧 待开始** |

---

## 运行测试

```bash
# 运行 WebSocket 专题已有实验测试
go test -race -v ./websocket/...
```
