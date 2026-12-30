# Lab 1：RFC 6455 二进制帧编解码、掩码引擎与线格式合规（Binary Framing & Masking）

> **动手写代码前强烈建议先做 5 分钟实操**：阅读 [Lab 1 前置实操手册](./HANDSON.md)，亲手用短脚本生成并核对 RFC 6455 §5.7 的官方测试向量与三档长度跳变点。  
> **前置知识衔接**：如果你尚未阅读过 [从第一性原理彻底理解 WebSocket](../prereq/websocket_first_principles.md) 和 [以 RFC 6455 学习如何读 RFC](../prereq/how_to_read_rfc_with_rfc6455.md)，建议先浏览一遍建立全局直觉。

---

## 目录

1. [一、为什么从 Framing 开始？从 SSE 的痛点到 TCP 字节流的“定界”问题](#一为什么从-framing-开始从-sse-的痛点到-tcp-字节流的定界问题)
2. [二、全景图与术语速查表（阅读零突兀）](#二全景图与术语速查表阅读零突兀)
3. [三、字节级端到端追踪：一帧数据如何穿越网线](#三字节级端到端追踪一帧数据如何穿越网线)
4. [四、协议不变量与对抗性威胁模型（RFC 6455 §5 红线清单）](#四协议不变量与对抗性威胁模型rfc-6455-5-红线清单)
5. [五、文件地图与已提供代码的设计缘由](#五文件地图与已提供代码的设计缘由)
6. [六、接口契约、设计缘由与思考脚手架（无伪代码剧透）](#六接口契约设计缘由与思考脚手架无伪代码剧透)
7. [七、测试分层、验收命令与协议级调试手册](#七测试分层验收命令与协议级调试手册)
8. [八、工程权衡与主流生产库对照](#八工程权衡与主流生产库对照)
9. [九、深度思考题](#九深度思考题)

---

## 一、为什么从 Framing 开始？从 SSE 的痛点到 TCP 字节流的“定界”问题

回顾前两章（[前置实验 1：RFC 6202](../prereq/rfc6202/README.md) 与 [前置实验 2：SSE](../prereq/sse/README.md)）我们已经走过的路：
- **HTTP Long Polling** 让服务端能在有事件时立刻推给客户端，但每次推送都要重新承受几百上千字节的 HTTP 请求/响应头；
- **SSE（WHATWG §9.2）** 用一条永不关闭的 `text/event-stream` 流彻底消灭了重复 HTTP 头，但它有两个基因局限：**① 只能服务端 → 客户端单向推**，**② 只能传 UTF-8 文本**（如果要传音频流、Protobuf 或游戏状态同步包，必须先 Base64 膨胀 33%）。

现在我们正式进入 **RFC 6455 WebSocket 协议栈**。为什么整个 WebSocket 系列的第一个代码 Lab 不是先写 HTTP 握手，而是先写最底层的**二进制帧编解码器（Framer）**？

答案来自**分层解耦的第一性原理**：
1. **TCP 不认识“消息”，只认识“字节流”**：你在发端调用两次 `conn.Write([]byte("Hello"))` 和 `conn.Write([]byte("World"))`，接收端一次 `conn.Read()` 完全可能读出 `"Hel"` 或 `"HelloWor"`。在无边界字节流上切分出独立消息的唯一办法，就是在载荷前加上**帧头（Framing）**。
2. **帧层是整个协议栈的地基**：无论是 Lab 3 的分片重组、Ping/Pong 心跳、优雅关闭，还是 Lab 4 的并发读写与隧道转发，最终全都要落到 `ReadFrame()` 和 `WriteFrame()` 这两个原子操作上。
3. **纯字节流接口极易做确定性验证**：把 Framer 建立在 Go 标准库的 `io.Reader` / `io.Writer` 之上（而非硬绑定 `net.Conn`），我们就可以在内存里用 `bytes.Buffer`、极端 1 字节拆包器（`oneByteReader`）和恶意畸形字节序列把所有协议边界一次测透，完全不受网络抖动影响。

---

## 二、全景图与术语速查表（阅读零突兀）

### 2.1 WebSocket 协议栈 4 大 Lab 分工全景

> **形象类比：把整个 WebSocket 协议栈想象成一家国际速递公司**
> - **Lab 1（本节：`lab01_framing`）= 标准化纸箱打包与防篡改封条**：规定纸箱长宽高怎么印在箱面（变长长度）、箱子类型标签怎么贴（Opcode）、寄件方向要不要套随机混淆外袋（Masking）。它不关心箱子里装的是半封信还是一整封信。
> - **Lab 2（`lab02_handshake`）= 海关通关与协议切换**：借道 HTTP/1.1 登记通关，核对暗号（`Sec-WebSocket-Accept`）和来源（`Origin`），把普通 HTTP 通道切换为速递专线。
> - **Lab 3（`lab01_conn`）= 分拣拼装与调度中心**：把拆成多个纸箱的大包裹按序拼回完整消息（分片重组）、检查文本包裹是否合法 UTF-8、让加急的探活指令（Ping/Pong/Close）走快车道插队。
> - **Lab 4（`lab02_concurrency`）= 并发流水线与流量闸门**：多线程并发寄件不串箱、收件慢的客户触发背压保护不撑爆仓库、定时发心跳清理僵尸线路。

```text
┌──────────────────────────────────────────────────────────┐
│  Lab 4: 并发读写泵 / 有界背压 / 心跳探活 / net.Conn 适配   │
├──────────────────────────────────────────────────────────┤
│  Lab 3: 分片重组 / 流式 UTF-8 / 控制帧插队 / Close 状态机  │
├──────────────────────────────────────────────────────────┤
│  Lab 2: HTTP/1.1 Upgrade 握手 / 安全校验 / 无损 Hijack    │
├══════════════════════════════════════════════════════════┤
│ ★ Lab 1 (本节): RFC 6455 §5 二进制帧编解码 & XOR 掩码 ★   │
│   输入/输出抽象: io.Reader / io.Writer（与 TCP/HTTP 解耦） │
└──────────────────────────────────────────────────────────┘
```

### 2.2 本节核心符号、位字段与术语速查表

| 符号 / 字段 | 位宽 / 类型 | 规范出处 | 一句话精准说明 |
| :--- | :--- | :--- | :--- |
| **`FIN`** | 1 bit (第 0 字节 bit 7) | RFC 6455 §5.2 | `1` 表示当前帧是本条消息的最后一个分片；`0` 表示后面还有 `OpContinuation` 续片。 |
| **`RSV1` / `RSV2` / `RSV3`** | 各 1 bit (第 0 字节 bit 6..4) | RFC 6455 §5.2 | 协议扩展保留位。在未协商扩展（如 `permessage-deflate`）时**必须全为 0**，否则必须判定协议错误。 |
| **`Opcode`** | 4 bits (第 0 字节 bit 3..0) | RFC 6455 §5.2 | 帧类型标识：`0x0` 续片、`0x1` 文本、`0x2` 二进制、`0x8` 关闭、`0x9` Ping、`0xA` Pong。最高位（`0x8`）为 1 即表示控制帧。 |
| **`MASK`** | 1 bit (第 1 字节 bit 7) | RFC 6455 §5.1 / §5.3 | `1` 表示帧头紧跟 4 字节 `Masking-Key` 且载荷已做 XOR 掩码；`0` 表示无掩码。 |
| **`Payload len`** | 7 bits (第 1 字节 bit 6..0) | RFC 6455 §5.2 | 载荷长度指示器：`0..125` 为真实长度；`126` 表示后跟 2 字节 `uint16`；`127` 表示后跟 8 字节 `uint64`。 |
| **`Masking-Key`** | 4 bytes (仅 `MASK=1` 时存在) | RFC 6455 §5.3 | 由客户端每帧独立生成的 32-bit 强随机密钥，对载荷第 `i` 字节做 `payload[i] ^ key[i % 4]`。 |
| **Big-Endian（大端序）** | 网络字节序 | RFC 6455 §5.2 | 高位字节存放在低地址（先发送）。Go 中对应 `binary.BigEndian`。 |
| **MSB（最高有效位）** | 1 bit | RFC 6455 §5.2 | 64-bit 扩展长度的第 0 字节 bit 7（即 `0x8000000000000000`）。RFC 强制该位必须为 `0`，确保长度可安全放入有符号 `int64`。 |
| **最小长度编码** | 编码约束 | RFC 6455 §5.2 | 必须用能容纳载荷长度的最短表示法：例如 `125` 不能用 `126` 档编码，`65535` 不能用 `127` 档编码。 |

---

## 三、字节级端到端追踪：一帧数据如何穿越网线

### 3.1 RFC 6455 §5.2 完整线格式位图

```text
 0                   1                   2                   3
 0 1 2 3 4 5 6 7 8 9 0 1 2 3 4 5 6 7 8 9 0 1 2 3 4 5 6 7 8 9 0 1
+-+-+-+-+-+-+-+-+-------+-+-------------+-------------------------------+
|F|R|R|R| opcode|M| Payload len |    Extended payload length    |
|I|S|S|S|  (4)  |A|     (7)     |             (16/64)           |
|N|V|V|V|       |S|             |   (if payload len==126/127)   |
| |1|2|3|       |K|             |                               |
+-+-+-+-+-------+-+-------------+ - - - - - - - - - - - - - - - +
|     Extended payload length continued, if payload len == 127  |
+ - - - - - - - - - - - - - - - +-------------------------------+
|                               |Masking-key, if MASK set to 1  |
+-------------------------------+-------------------------------+
| Masking-key (continued)       |          Payload Data         |
+-------------------------------- - - - - - - - - - - - - - - - +
```

### 3.2 真实样本追踪：客户端向服务端发送 `"Hello"`

假设客户端要发送 `Frame{FIN: true, Opcode: OpText, Payload: []byte("Hello")}`，随机抽到的 `Masking-Key` 为 `0x37 0xfa 0x21 0x3d`：

```text
【发端：RoleClient.WriteFrame】
  1. 校验帧合法性：RSV1..3 全为 false，OpText 为已知操作码 -> 通过。
  2. 组装 2 字节基础头：
       byte[0] = (1 << 7) | 0x01           = 0x81  (FIN=1, RSV=000, Text=0x1)
       byte[1] = (1 << 7) | 5              = 0x85  (MASK=1, PayloadLen=5 <= 125)
  3. 写入 4 字节 Masking-Key：37 fa 21 3d
  4. 计算掩码载荷（★ 不可修改调用方的 "Hello" 原切片！）：
       i=0: 'H'(0x48) ^ 0x37 = 0x7f
       i=1: 'e'(0x65) ^ 0xfa = 0x9f
       i=2: 'l'(0x6c) ^ 0x21 = 0x4d
       i=3: 'l'(0x6c) ^ 0x3d = 0x51
       i=4: 'o'(0x6f) ^ 0x37 = 0x58
  5. 线上发出的完整 11 字节：
       81 85  37 fa 21 3d  7f 9f 4d 51 58

【TCP 传输途中（可能被拆成任意碎片，例如 1B + 3B + 7B）】

【收端：RoleServer.ReadFrame】
  1. 完整读满 2 字节基础头：81 85
       FIN=true, RSV=0, Opcode=OpText(0x1), MASK=true, len7=5
  2. 校验角色掩码规则：我是 RoleServer，对方发来 MASK=true -> 合规！
  3. 校验 RSV / Opcode / 控制帧限制 -> 全部合规！
  4. 解析真实长度 = 5，检查 5 <= MaxPayloadSize -> 合规！
  5. 完整读满 4 字节 Masking-Key：37 fa 21 3d
  6. 分配 5 字节缓冲，完整读满掩码载荷：7f 9f 4d 51 58
  7. 原地异或解掩码 -> 还原为 "Hello"，返回 Frame{FIN: true, Opcode: OpText, Payload: "Hello"}。
```

---

## 四、协议不变量与对抗性威胁模型（RFC 6455 §5 红线清单）

编写网络协议解析器时，必须把自己置于**“面对互联网上恶意构造畸形包的攻击者”**的视角。RFC 6455 §5 的每一条 `MUST` / `MUST NOT` 背后都有明确的安全或互操作原因：

| 协议红线（Invariant） | 为什么 RFC 这样规定？（攻击面 / 故障模式） | 违规时的可观测错误 |
| :--- | :--- | :--- |
| **1. 非对称掩码强制校验**<br>客户端→服务端必须 `MASK=1`；服务端→客户端必须 `MASK=0` | 防止恶意网页在明文 `ws://` 载荷中伪造 `GET /jquery.js HTTP/1.1` 毒化沿途老旧透明 HTTP 缓存代理（RFC 6455 §10.3）。服务端回包不会构成客户端发出的伪造 HTTP 请求，故无需掩码以节省 CPU 与 4 字节带宽。 | `ErrMaskViolation` |
| **2. 64-bit 长度最高位（MSB）必须为 0** | 避免不同语言在无符号 `uint64` 与有符号 `int64` 间转换时发生整数溢出（负数长度导致切片越界或绕过上限检查）。 | `ErrInvalidPayloadLen` |
| **3. 必须使用最小长度编码** | 若允许同一长度有多种编码（如用 16-bit 编 `5`），中间安全审查设备与后端服务器的解析器可能对长度理解不一致，引发**协议走私（Frame Smuggling）**。Autobahn 测试套件明确将其判为违规。 | `ErrInvalidPayloadLen` |
| **4. 先校验 `MaxPayloadSize`，再分配内存** | **经典 OOM DoS 攻击**：攻击者只需发 10 字节帧头，在 64-bit 长度里填 `16 GiB`（`0x0000000400000000`），然后什么也不发。如果解析器先 `make([]byte, length)` 再 `io.ReadFull`，单条连接就能把服务器内存瞬间打爆！ | `ErrFrameTooLarge` |
| **5. 控制帧不可分片且载荷 ≤ 125B** | 控制帧（Ping/Pong/Close）必须允许在数据分片中途**插队处理**。如果控制帧自己也能分片或长达数 MB，接收端就得为控制帧维护独立重组缓冲，彻底破坏“轻量即时控制通道”的设计初衷。 | `ErrFragmentedControl` / `ErrControlPayloadTooLarge` |
| **6. 未协商扩展时 `RSV1..3` 必须全 0；未知 Opcode 必须拒绝** | 防止对端偷偷发送本端不理解的扩展数据（例如没协商压缩却发来 `RSV1=1` 的压缩帧），避免静默数据损坏。 | `ErrReservedBits` / `ErrUnknownOpcode` |
| **7. 帧边界 `EOF` vs 帧中途 `EOF`** | 在读取新帧的第 0 字节时遇到 `io.EOF` 代表对端正常关闭了底层流；但如果在读了 1 字节头或半截载荷后遇到 `io.EOF`，说明传输被异常截断，必须向调用方暴露 `io.ErrUnexpectedEOF` 而非误判为正常结束。 | `io.EOF` vs `io.ErrUnexpectedEOF` |

---

## 五、文件地图与已提供代码的设计缘由

### 5.1 文件地图

| 文件 | 状态 | 职责说明 |
| :--- | :--- | :--- |
| [protocol.go](./protocol.go) | **已提供** | 定义 `Opcode`、`Role`、`Frame`、`Config`、全部哨兵错误，以及 `Opcode` 辅助方法和参考实现 `HeaderSize` |
| [framer.go](./framer.go) | **待你实现** | 当前仅含最小可编译空壳（零私有字段、零伪代码注释），由你自主设计内部结构并实现 `Framer` 与 `MaskBytes` |
| [framer_test.go](./framer_test.go) | **已提供** | 覆盖 RFC 6455 §5.7 标准向量、极端 1 字节 TCP 拆包、三档长度边界、Autobahn 违规用例与 OOM DoS 防御的本地闭环测试 |
| [HANDSON.md](./HANDSON.md) | **已提供** | 零依赖前置实操手册，亲手观测比特位与三档长度编码 |

### 5.2 为什么已提供的 [protocol.go](./protocol.go) 要这样设计？

在动手写代码前，先看懂 `protocol.go` 里的**三个刻意为之的架构决策**：

1. **为什么 `Frame` 结构体里刻意没有 `Masked bool` 和 `MaskKey [4]byte`？**
   - 这是系统设计中著名的 **“Make Illegal States Unrepresentable（让非法状态无法被表达）”** 原则。
   - 在 RFC 6455 中，一帧是否掩码**完全取决于端点角色（`RoleClient` / `RoleServer`）**，而不是由业务代码每发一帧时手动填一个 `Masked: true`。如果把 `MaskKey` 暴露在 `Frame` 上，调用方极易犯两个致命错误：① 忘记设 `Masked: true` 导致被服务端断链；② 复用全零或静态密钥，违反 RFC 6455 §5.3 的不可预测随机性要求。
2. **为什么 `Config` 里提供可选的 `MaskSource io.Reader`？**
   - 生产环境必须使用密码学安全随机源 `crypto/rand.Reader`；但单元测试如果要严格比对 RFC 6455 §5.7 的精确十六进制输出（`37 fa 21 3d`），真随机源会让测试变得不可复现。
   - 通过依赖注入 `MaskSource`（为空时默认回落到 `crypto/rand.Reader`），同时兼顾了**生产安全性**与**测试确定性**——这是 Go 标准库和高质量系统代码中极其常见的接口技巧。
3. **为什么 `NewFramer` 接收 `io.Reader` 和 `io.Writer`，而不是 `net.Conn`？**
   - 遵循 Go 的 **“Accept interfaces, return structs”** 与最小接口原则。`Framer` 根本不需要 `LocalAddr()`、`SetDeadline()` 等 TCP 方法，只需要读写字节流。解耦后，Lab 2 可以把带 `bufio.Reader` 预读缓存的接管连接无缝喂给它，测试中也可以直接传入 `bytes.Buffer` 或 `oneByteReader`。

---

## 六、接口契约、设计缘由与思考脚手架（无伪代码剧透）

> **阅读说明**：本节不会给你逐行翻译 `if/else` 伪代码，而是像真实工程 RFC / 接口设计文档一样，明确给出每个 API 的**可观测契约（Contract & Invariants）**、**接口设计缘由**，以及帮助你自行推导出正确实现的**思考脚手架（Design Prompts）**。

### 6.1 `MaskBytes(key [4]byte, dst, src []byte)`

- **设计缘由**：掩码变换是帧层最热点的 CPU 操作（客户端发出的每一个字节都要经过它）。把它独立成纯函数原语，既便于单测覆盖所有长度对齐边界，也允许你后续自由做按 `uint32`/`uint64` 字长批处理的优化（而不影响 `Framer` 结构）。
- **接口契约与不变量**：
  - 将 `src[i] ^ key[i%4]` 写入 `dst[i]`（覆盖 `0 <= i < len(src)`；调用方保证 `len(dst) >= len(src)`）。
  - **原地与非原地双兼容**：当 `dst` 与 `src` 指向不同底层数组时，**严禁修改 `src` 的任何字节**；当 `dst` 与 `src` 指向同一切片（`MaskBytes(key, buf, buf)`）时，必须正确完成原地异或。
  - 对空切片（`len(src) == 0`）必须安全无操作。
- **思考脚手架**：
  1. 为什么在 `ReadFrame` 里可以对刚分配的缓冲区做**原地解掩码**，而在 `WriteFrame` 里却**绝对不能**对 `frame.Payload` 做原地掩码？
  2. 如果你想把逐字节循环优化为一次异或 8 字节（`uint64`），当载荷长度不是 8 的倍数时，尾部剩余字节和密钥偏移（`i % 4`）该如何处理才不会错位？

### 6.2 `NewFramer(r io.Reader, w io.Writer, cfg Config) (*Framer, error)`

- **设计缘由**：将角色校验、默认参数归一化（`MaxPayloadSize`、`MaskSource`）收敛在构造阶段一次性完成，使后续高频调用的 `ReadFrame` / `WriteFrame` 处于已知合法的不变状态，避免每次读写都重复防御配置非法。
- **接口契约与不变量**：
  - `cfg.Role` 必须为 `RoleClient` 或 `RoleServer`，否则返回 `ErrInvalidRole`。
  - `cfg.MaxPayloadSize <= 0` 时，自动采用 `DefaultMaxPayloadSize`（1 MiB）。
  - `cfg.MaskSource == nil` 时，自动采用 `crypto/rand.Reader`。
  - 允许 `r` 或 `w` 之一为 `nil`（支持只读或只写单向测试场景，例如只测编码或只测解码）。
- **思考脚手架**：
  - `Framer` 结构体内部需要保存哪些状态？是否需要一个固定大小的栈上/结构体小缓冲来避免每读一帧都在堆上分配帧头切片？

### 6.3 `(*Framer).ReadFrame() (Frame, error)`

- **设计缘由**：作为接收路径的唯一协议入口，它必须像“安检闸机”一样，在把任何字节交给上层状态机（Lab 3）之前，彻底拦截所有线格式畸形、角色违规与内存炸弹。
- **接口契约与不变量**：
  - **抗 TCP 拆包**：底层 `io.Reader` 可能每次只返回 1 个字节，必须确保完整读齐帧头、扩展长度、掩码密钥与全部载荷后再返回。
  - **EOF 语义精确区分**：帧首第 0 字节遇到 `io.EOF` 时原样返回 `io.EOF`；一旦已经读入至少 1 字节后遇到 `io.EOF`，必须返回 `io.ErrUnexpectedEOF`。
  - **严格按协议红线校验**：依次覆盖 `RSV1..3`（`ErrReservedBits`）、`Opcode` 合法性（`ErrUnknownOpcode`）、角色掩码对称性（`ErrMaskViolation`）、控制帧不可分片（`ErrFragmentedControl`）与载荷 ≤ 125B（`ErrControlPayloadTooLarge`）、最小长度编码与 64-bit MSB=0（`ErrInvalidPayloadLen`）、载荷上限（`ErrFrameTooLarge`）。
  - **先验后分（OOM 防线）**：必须在为载荷分配切片**之前**完成长度上限校验。
  - **输出净载荷**：返回的 `Frame.Payload` 必须是已经解掩码后的明文字节；对于空载荷帧，允许返回 `nil` 或空切片。
- **思考脚手架**：
  1. 当 `ReadFrame` 读完前 2 字节基础头后，遇到 `len7 == 126` 并且 `Opcode == OpPing` 时，应该报 `ErrControlPayloadTooLarge` 还是 `ErrInvalidPayloadLen`？为什么校验顺序会影响测试与报错的清晰度？
  2. 如果读取第 0 字节遇到 `io.EOF`，直接调用 `io.ReadFull(r, hdr[:2])` 返回的是 `io.EOF` 还是 `io.ErrUnexpectedEOF`？查阅 Go 标准库 `io.ReadFull` 的文档注释确认一下——这往往是一个令人惊喜的细节！
  3. 对 64-bit 扩展长度 `uint64`，在哪些边界值上需要拒绝？（提示：最小编码下界、MSB 最高位、以及与 `int64` / `MaxPayloadSize` 比较时的溢出问题。）

### 6.4 `(*Framer).WriteFrame(frame Frame) error`

- **设计缘由**：发送端同样必须守住协议不变量（“Be strict in what you send”），绝不把非法帧写入底层流污染对端；同时必须遵守**调用方数据不可变契约**，避免调用方在重发、广播或打日志时发现自己的 `[]byte` 莫名其妙变成了乱码。
- **接口契约与不变量**：
  - **先校验再写入**：若 `frame` 违反 `RSV`、未知 `Opcode`、控制帧分片或控制帧超长等规则，必须返回对应哨兵错误，且**向底层 `io.Writer` 写入 0 字节**。
  - **最小长度编码**：必须根据 `len(frame.Payload)` 自动选择 7-bit / 16-bit / 64-bit 中最短的合法表示法。
  - **角色自动掩码**：`RoleClient` 必须从 `MaskSource` 读取 4 字节随机密钥，置 `MASK=1` 并写入掩码后的载荷；`RoleServer` 必须置 `MASK=0` 且直接写入明文载荷。
  - **绝不篡改调用方内存**：无论是否掩码，`WriteFrame` 返回后，`frame.Payload` 中的原始字节必须保持完全不变。
- **思考脚手架**：
  1. 如果底层 `w` 是一个真实的 TCP `net.Conn`，把帧头和载荷拆成多次 `w.Write()` 调用会有什么性能或网络包碎片隐患（如 Nagle 算法与小包问题）？在小帧场景下如何合并写出，而超大帧场景下又该如何避免无谓的巨型内存拷贝？
  2. 如果 `MaskSource.Read` 返回了错误（例如随机源不足），你是否保证不会先写出半个帧头再报错？

---

## 七、测试分层、验收命令与协议级调试手册

### 7.1 测试分层结构（[framer_test.go](./framer_test.go)）

| 测试层级 | 测试函数 | 验证的核心能力 |
| :--- | :--- | :--- |
| **Level 1：基础原语与标准向量** | `TestMaskBytes_RFC57VectorAndInPlace`<br>`TestFramer_RFC57WireVectors` | RFC 6455 §5.7 官方十六进制字节对照、原地/非原地掩码、调用方切片不可变性、极端 1 字节 TCP 拆包 |
| **Level 1：变长编码边界** | `TestFramer_LengthBoundariesAndRoundTrip` | `0 / 1 / 125 / 126 / 127 / 65535 / 65536 / 70000` 全部跳变点编码长度与往返一致性 |
| **Level 2：Autobahn 合规与对抗** | `TestFramer_ReadAdversarialViolations` | 对应 Autobahn 2.x/3.x/4.x 经典用例：RSV 非零、保留 Opcode、角色掩码违规、控制帧分片/超长、非最小长度、MSB=1、16 GiB 长度 OOM 防御、截断包与干净 EOF |
| **Level 2：发端防御** | `TestFramer_WriteValidationAndConstructor` | 构造参数校验、非法帧零字节写出保障 |

### 7.2 验收命令

```bash
# 仅跑单个测试定位问题（推荐开发阶段逐个攻克）
go test -race -v -run TestMaskBytes ./websocket/lab01_framing/...
go test -race -v -run TestFramer_RFC57WireVectors ./websocket/lab01_framing/...

# 运行 Lab 1 全部验收测试
go test -race -v ./websocket/lab01_framing/...
```

### 7.3 像协议工程师一样调试（Debugging Playbook）

1. **字节比对失败时**：不要只看报错数字，把期望值与实际值按 `% x`（带空格的十六进制）和 `%08b`（前两字节二进制）打印出来，逐位核对 `FIN | RSV | Opcode` 和 `MASK | Len7`。
2. **`WriteFrame` 测试报 `mutated caller payload`**：检查你是不是在写客户端帧时对 `frame.Payload` 做了原地 `MaskBytes(key, frame.Payload, frame.Payload)`。
3. **`DoS_Huge64BitLengthRejectedBeforeAlloc` 超时或内存暴涨**：说明你的代码在检查 `length > maxPayload` 之前就执行了 `make([]byte, length)`，调整检查与分配的先后顺序。
4. **`TruncatedHeader` 返回 `io.EOF` 而非 `io.ErrUnexpectedEOF`**：检查对 `io.ReadFull` 返回值的处理——读 2 字节头时，读到 0 字节它返回 `io.EOF`，读到 1 字节它返回 `io.ErrUnexpectedEOF`；而在读后续扩展长度、密钥和载荷时，遇到 `io.EOF` 意味着半路断流，应统一转为 `io.ErrUnexpectedEOF`！

---

## 八、工程权衡与主流生产库对照

本 Lab 的 `Framer` 聚焦于清晰度与协议严格性，每个读入帧会分配一块载荷切片；在真实百万连接级 Go WebSocket 库中，帧层还会做如下进阶优化：

- **`gorilla/websocket`**：在连接上预分配固定大小的读/写缓冲区，并通过 `NextReader()` / `NextWriter()` 提供流式 `io.Reader`/`io.Writer`，避免大消息整帧拷入内存；掩码运算采用按 `uint64` 字长（8 字节一次）展开。
- **`coder/websocket`**：使用 `sync.Pool` 复用读写缓冲区，并在 `Write` 路径尽量将帧头与短载荷拼入单次 `writev` / `Write` 系统调用。
- **`gobwas/ws`**：追求极致零分配，将 `Header` 编码与 `Payload` 读写彻底解耦，甚至配合 `epoll`/`kqueue` 实现无常驻读协程的事件驱动架构。

---

## 九、深度思考题

1. **为什么 RFC 6455 只要求客户端→服务端做掩码，而服务端→客户端不掩码？** 如果今天全网几乎都已经强制使用 TLS（`wss://`）了，你认为新设计的协议（如基于 HTTP/3 的 WebTransport）还需要类似 XOR Masking 的机制吗？为什么？
2. **思考一下 `MaskBytes` 在现代 CPU 上的性能**：如果服务端每秒要处理 2 GB/s 的客户端上行 WebSocket 流量，逐字节 `for i := range src` 和按 8 字节 `uint64` / SIMD（AVX2）批处理，性能差距大概在什么量级？在 Go 中如果不引入汇编，仅靠 `encoding/binary` 按 8 字节展开能提升多少？
3. **非最小长度编码的取舍**：RFC 6455 §5.2 明确要求**发送方**必须用最小长度编码，但对**接收方**是否必须拒绝非最小编码，不同实现曾有过争论（Autobahn 测试套件明确要求拒绝）。从“Postel 定律（宽进严出）”与“安全解析一致性（防协议走私）”两个对立视角，谈谈为什么现代安全协议越来越倾向于“严进严出”。
