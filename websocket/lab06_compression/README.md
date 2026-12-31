# Lab 6：RFC 7692 压缩扩展（`permessage-deflate`）与解压炸弹防御

> **动手写代码前强烈建议先做 3 分钟实操**：阅读 [Lab 6 前置实操手册](./HANDSON.md)，亲手复现 RFC 7692 官方 `"Hello"` 向量与 1000:1 的 Zip Bomb。  
> **与前序 Lab 的衔接**：在 [Lab 1](../lab01_framing/README.md) 里我们严格要求 `RSV1/2/3` 必须全为 0；本 Lab 正式解锁 RFC 6455 预留的 **`RSV1` 扩展位**，实现互联网上使用最广泛的 WebSocket 扩展——**RFC 7692 `permessage-deflate`**。

---

## 目录

1. [一、为什么需要 `permessage-deflate`？从高频 JSON 广播的带宽账单说起](#一为什么需要-permessage-deflate从高频-json-广播的带宽账单说起)
2. [二、全景图与术语速查表（阅读零突兀）](#二全景图与术语速查表阅读零突兀)
3. [三、字节级端到端追踪：一帧 `"Hello"` 如何压缩、去尾、标 `RSV1` 并安全解压](#三字节级端到端追踪一帧-hello-如何压缩去尾标-rsv1-并安全解压)
4. [四、协议不变量与安全红线（Zip Bomb 与 CRIME 攻击）](#四协议不变量与安全红线zip-bomb-与-crime-攻击)
5. [五、文件地图与已提供代码的设计缘由](#五文件地图与已提供代码的设计缘由)
6. [六、接口契约、设计缘由与思考脚手架（无伪代码剧透）](#六接口契约设计缘由与思考脚手架无伪代码剧透)
7. [七、测试分层、验收命令与调试手册](#七测试分层验收命令与调试手册)
8. [八、工程权衡与主流生产库对照](#八工程权衡与主流生产库对照)
9. [九、深度思考题](#九深度思考题)

---

## 一、为什么需要 `permessage-deflate`？从高频 JSON 广播的带宽账单说起

在股票行情推送、多人协作文档或游戏状态同步中，WebSocket 帧头已经压到了 2 字节，但**业务载荷本身往往是高度冗余的 JSON 文本**（重复的字段名 `"symbol"`、`"timestamp"`、`"price"`）。
- 如果每一条 2 KB 的 JSON 行情都裸发，1 万在线用户每秒推 10 条就是 **200 MB/s（1.6 Gbps）** 的出网带宽；
- 启用 **RFC 7692 `permessage-deflate`**（基于 LZ77 + 哈夫曼编码的 Raw DEFLATE）后，同类 JSON 载荷通常能压到原来的 **15% ~ 25%**，带宽账单立省 75% 以上！

但压缩不是免费午餐——它立刻带来三个必须正视的系统工程问题：
1. **如何让双端在握手时优雅协商扩展参数**（老客户端不支持压缩时自动降级为明文帧）？
2. **如何防止攻击者发一个 2 KB 的 Zip Bomb 把服务端解压成 2 GB 直接 OOM**？
3. **为什么不能对控制帧（Ping/Pong/Close）置 `RSV1=1`**，以及滑动窗口（Context Takeover）开启与关闭在 10 万连接下的内存天壤之别？

---

## 二、全景图与术语速查表（阅读零突兀）

### 2.1 RFC 7692 压缩扩展工作全景

> **形象类比：真空压缩袋**
> - **普通数据帧（`RSV1=0`）**：衣服直接装纸箱寄出。
> - **压缩数据帧（`RSV1=1`）**：把衣服抽真空塞进纸箱（Raw DEFLATE），在箱子表面贴一张醒目的 **“已抽真空（`RSV1=1`）”** 贴纸；并且为省空间把封口多余的 4 厘米塑料边（`00 00 ff ff`）剪掉，收件人拆箱前再补回去抽开！
> - **安全红线**：拆真空袋时必须套一个**固定容积的防爆笼（`MaxDecompressedSize`）**——一旦里面装的是压缩弹簧（Zip Bomb），顶到笼壁立刻报警扔掉！

```text
  明文载荷 ("Hello")
        │
        ▼  compress/flate (Raw DEFLATE) + Flush()
  f2 48 cd c9 c9 07 00  00 00 ff ff
        │  剥离尾部 4B ──┘
        ▼
  线上帧: [FIN=1, RSV1=1, OpText] + [f2 48 cd c9 c9 07 00]
        │
        ▼  收端检查 RSV1==1 (且非控制帧！) -> 补回 00 00 ff ff
  io.LimitReader(flate.NewReader(...), MaxDecompressedSize + 1)
        │  若解压超过 MaxDecompressedSize -> 立即报 ErrDecompressedTooLarge！
        ▼
  还原明文 ("Hello")
```

### 2.2 本节核心术语速查表

| 术语 / 字段 | 规范出处 | 一句话精准说明 |
| :--- | :--- | :--- |
| **`Sec-WebSocket-Extensions`** | RFC 6455 §9 / RFC 7692 §7.1 | HTTP Upgrade 握手头，用来协商扩展名与参数（如 `permessage-deflate; client_no_context_takeover`）。 |
| **Raw DEFLATE** | RFC 1951 / Go `compress/flate` | 纯粹的 DEFLATE 压缩流，**不含** gzip 头或 zlib 头/尾。Go 标准库对应 `compress/flate`（而非 `compress/gzip` 或 `compress/zlib`）。 |
| **`0x00 0x00 0xFF 0xFF`** | RFC 7692 §7.2.1 | `Z_SYNC_FLUSH` 产生的固定 4 字节空非压缩块尾标。发送前必须剥离以省 4 字节，解压前必须补回让解压器正确结束。 |
| **`no_context_takeover`** | RFC 7692 §7.1.1 | 禁止跨消息复用 LZ77 滑动字典（每条消息独立压缩）。虽然压缩率略降，但不用为每条连接常驻 32~64 KB 压缩字典内存，高并发服务强烈推荐开启！ |
| **`max_window_bits`** | RFC 7692 §7.1.2 | LZ77 滑动窗口大小的对数（合法范围 `8..15`，默认 `15` 即 $2^{15}=32\text{ KiB}$）。 |
| **Zip Bomb（解压炸弹）** | 安全威胁 | 极小压缩载荷（如几 KB 全零）解压后膨胀上千倍，绕过帧长限制直接打爆接收端内存。 |

---

## 三、字节级端到端追踪：一帧 `"Hello"` 如何压缩、去尾、标 `RSV1` 并安全解压

```text
【发送端（RoleClient, 假定 MaskKey = 01 02 03 04）】
  1. 原文: "Hello" (5 字节)
  2. flate.NewWriter(&buf, level) -> Write("Hello") -> Flush()
     得到 11 字节: f2 48 cd c9 c9 07 00  00 00 ff ff
  3. 剥离尾部 4 字节 (00 00 ff ff) -> 7 字节压缩载荷: f2 48 cd c9 c9 07 00
  4. 封装帧头:
       byte[0] = FIN(0x80) | RSV1(0x40) | OpText(0x01) = 0xC1  <-- 注意 RSV1=1！
       byte[1] = MASK(0x80) | len(7)                   = 0x87
     随后写入 4B MaskKey + 掩码后的 7B 压缩载荷。

【接收端（RoleServer）】
  1. 解析帧头: FIN=1, RSV1=1, RSV2=0, RSV3=0, Opcode=OpText(0x1)
  2. 校验: Opcode 不是控制帧（若 OpPing 带 RSV1=1 立即报 ErrControlFrameCompressed）
  3. 解掩码得到 7B: f2 48 cd c9 c9 07 00
  4. 拼回 FlateTail (00 00 ff ff)，交给 flate.NewReader + io.LimitReader(..., MaxDecompressedSize+1)
  5. 读取出 5B "Hello"，未超过上限 -> 返回 (OpText, "Hello", true, nil)！
```

---

## 四、协议不变量与安全红线（Zip Bomb 与 CRIME 攻击）

| 红线 | 为什么必须死守？ | 对应错误 |
| :--- | :--- | :--- |
| **1. 控制帧严禁设置 `RSV1=1`** | RFC 7692 §6 明确规定压缩扩展仅作用于数据帧（Text/Binary），Ping/Pong/Close 绝不可压缩。 | `ErrControlFrameCompressed` |
| **2. 解压必须流式限长，绝不能先 `io.ReadAll` 再判长度** | 如果先 `io.ReadAll(flateReader)` 再检查 `len(out) > limit`，2 KB 的 Zip Bomb 早就把 2 GB 内存吃完了！必须用 `io.LimitReader(fr, limit+1)` 在读到第 `limit+1` 字节时立刻停手报错！ | `ErrDecompressedTooLarge` |
| **3. 握手窗口位数合法性校验（`8..15`）** | RFC 7692 §7.1.2 规定 `server_max_window_bits` / `client_max_window_bits` 必须是 8 到 15 的十进制整数，非法值必须拒绝该扩展提议。 | `ErrInvalidExtensionHeader` |
| **4. 隐私与 CRIME 侧信道警告（工程认知）** | 在 TLS（`wss://`）连接上，如果把**攻击者可控输入**与**机密 Token/Cookie** 拼在同一条开启压缩的消息里，攻击者可通过观察密文长度变化逐字节猜出机密（类似 HTTPS CRIME 攻击）。敏感鉴权消息应显式发送未压缩帧（`RSV1=0`）！ | 工程安全设计原则 |

---

## 五、文件地图与已提供代码的设计缘由

| 文件 | 状态 | 职责说明 |
| :--- | :--- | :--- |
| [protocol.go](./protocol.go) | **已提供** | 定义 `ExtensionName`、`FlateTail`、`DeflateParams`、`CompressConfig`、哨兵错误及参考函数 `FormatExtensionHeader` |
| [negotiate.go](./negotiate.go) | **待你实现** | 仅含最小可编译空壳，实现 `ParseExtensionOffers` 与 `NegotiateDeflate` |
| [deflate.go](./deflate.go) | **待你实现** | 仅含最小可编译空壳，实现 `Compressor`（压缩、防炸弹解压、带 `RSV1` 的帧读写） |
| [compression_test.go](./compression_test.go) | **已提供** | 覆盖参数解析与非法窗口拦截、RFC 7692 官方 `"Hello"` 向量、2 MiB Zip Bomb 防御与控制帧 `RSV1` 拒绝 |
| [HANDSON.md](./HANDSON.md) | **已提供** | 零依赖前置实操手册，观测 Raw DEFLATE 尾标与 1000:1 压缩炸弹 |

---

## 六、接口契约、设计缘由与思考脚手架（无伪代码剧透）

### 6.1 `ParseExtensionOffers` 与 `NegotiateDeflate`（[negotiate.go](./negotiate.go)）

- **设计缘由**：HTTP 握手头里客户端可能同时提出多个候选扩展（逗号 `,` 分隔不同 offer，分号 `;` 分隔同一 offer 内的参数），需要独立于底层 I/O 做严格词法解析与协商。
- **接口契约与不变量**：
  - 逗号分隔的各 offer 中，非 `permessage-deflate` 的扩展名（如老旧的 `x-webkit-deflate-frame`）静默忽略；
  - 对 `permessage-deflate` 的参数：`server_no_context_takeover`、`client_no_context_takeover` 为无值布尔开关；`server_max_window_bits`、`client_max_window_bits` 若带值，必须是 `8..15` 的合法整数（允许可选双引号包裹），否则返回 `ErrInvalidExtensionHeader`；
  - `NegotiateDeflate` 结合客户端候选与服务端偏好（如服务端强制 `ServerNoContextTakeover: true`）选出最终协商结果。

### 6.2 `Compressor`（[deflate.go](./deflate.go)）

- **设计缘由**：将 RFC 7692 压缩状态与线格式 `RSV1` 帧收发收敛在一个清晰组件内，同时把 `MaxDecompressedSize` 作为一等安全参数。
- **接口契约与不变量**：
  - `Compress(plaintext)`：使用 `compress/flate` 执行 Raw DEFLATE 并 `Flush()`，剥离末尾 4 字节 `FlateTail` 返回。
  - `Decompress(compressed)`：补回 `FlateTail`（或通过 `io.MultiReader` 零拷贝拼接！）交给 `flate.NewReader`，**在流式读取阶段**即强制 `MaxDecompressedSize` 上限，超过立即返回 `ErrDecompressedTooLarge`；非法压缩流返回 `ErrInvalidCompressedData`。
  - `WriteCompressedMessage`：拒绝控制帧（`ErrControlFrameCompressed`），压缩数据后写出 `FIN=true, RSV1=true` 且按 `Role` 正确掩码的完整帧。
  - `ReadMaybeCompressedMessage`：读取完整帧（支持 `RSV1=0` 和 `RSV1=1`，拒绝 `RSV2/RSV3` 非零与角色掩码违规）；若控制帧置 `RSV1=1` 返回 `ErrControlFrameCompressed`；若数据帧置 `RSV1=1` 则解压后返回 `(op, plain, true, nil)`。
- **思考脚手架**：
  1. 在 `Decompress` 里拼接 `FlateTail` 时，如果用 `append(compressed, FlateTail[:]...)` 有什么潜在坑？（提示：会不会篡改调用方底层数组？改用 `io.MultiReader(bytes.NewReader(compressed), bytes.NewReader(FlateTail[:]))` 是不是既零拷贝又绝对安全？）
  2. `io.LimitReader(fr, limit+1)` 为什么是 **`limit + 1`** 而不是 `limit`？如果刚好解压出 `limit` 字节，用 `limit` 怎么区分“刚好等于上限（合法）”和“后面还有更多字节（超限）”？
  3. 为什么 Lab 1 的 `Framer` 会直接拒绝 `RSV1=1`？在本 Lab 的 `WriteCompressedMessage` / `ReadMaybeCompressedMessage` 中，你该如何干净地复用 Lab 1 的 `MaskBytes` / `HeaderSize` 同时放行数据帧的 `RSV1=1`？

---

## 七、测试分层、验收命令与调试手册

| 测试函数 | 验证的核心能力 |
| :--- | :--- |
| `TestNegotiateDeflate_ParsingAndParameters` | 多 offer 解析、忽略未知扩展、拒绝 `window_bits=7/16/abc` |
| `TestCompressor_RFC7692HelloVector` | 解压 RFC 7692 §7.2.3.1 官方 `f2 48 cd c9 c9 07 00` 向量 + JSON 压缩率与无尾标校验 |
| `TestCompressor_ZipBombDefense` | 2 MiB 全零压成 2 KB 炸弹，64 KiB 上限下立刻返回 `ErrDecompressedTooLarge` |
| `TestCompressor_FrameRSV1AndControlFrameRejection` | 压缩帧 `RSV1=1` 端到端往返 + 严禁控制帧压缩 |

```bash
go test -race -v ./websocket/lab06_compression/...
```

---

## 八、工程权衡与主流生产库对照

### 8.1 能不能压小，只看 WebSocket `payload` 本身有没有冗余

`permessage-deflate` 只作用于 WebSocket 帧的 payload。只要 payload 本身是高熵随机字节（已加密的密文、已编码的音视频帧），DEFLATE 就几乎压不小，甚至可能因块头开销略微变大，纯白烧 CPU。

尤其要注意区分 **“WS 跑在 TLS 上”** 和 **“TLS/AEAD 塞进 WS payload”**：

| 场景 | 协议栈层次 | WS payload 里是什么 | `permessage-deflate` 效果 |
| :--- | :--- | :--- | :--- |
| **普通 `wss://` 业务**<br>（WS 跑在 TLS 上） | `TCP → TLS → WS → 明文 JSON` | 明文 JSON / 文本 | **能压小**（压缩发生在 TLS 加密**之前**；仅需注意上文 §4 的 CRIME 侧信道风险） |
| **WS 代理隧道**<br>（加密流量塞进 WS payload） | `TCP → (外层 TLS) → WS → 内层 TLS / AEAD 密文` | 加密后的高熵随机字节 | **压不动**，白烧 CPU，应关闭 |
| **音视频网关**<br>（Opus / AAC / H.264 等媒体帧） | `TCP → (TLS) → WS → 编码后媒体帧` | 已经做过有损/熵压缩的高熵码流 | **压不动**，增加 CPU 与端到端延迟 |

### 8.2 混合传输怎么办？（JSON 控制指令与 Opus 共用同一条 WS）

RFC 7692 叫 **`permessage`-deflate** 而不是 `perconnection`-deflate：压缩标志 **`RSV1` 是按消息打在首帧上的**，握手协商成功后完全允许发端按消息决定压不压。在控制指令 + Opus 混传的常见场景里，通常有三种权衡：

1. **按消息分流（最精准）**：`OpText`（大段 JSON 控制指令、转录文本、SDP 等）超过阈值时置 `RSV1=1` 压缩；`OpBinary`（Opus 音频帧）始终置 `RSV1=0` 原样直发（如 `gorilla/websocket` 的 `EnableWriteCompression(bool)`，或 `coder/websocket` 的按阈值压缩）。
2. **控制指令都很小时，直接全局关闭**：几十字节的短 JSON 压下来省不了多少带宽，若对端不支持 `no_context_takeover`，只要握手开了压缩，哪怕 99% 的帧是不压的 Opus，连接仍要白占滑动窗口内存。
3. **强开 `no_context_takeover` + `sync.Pool` 复用 + 按消息开关**：空闲连接不常驻压缩状态，仅在压缩大 `OpText` 消息时从池中借出 `flate.Writer`、用完 `Reset()` 归还；发 Opus 时完全不碰池子。

### 8.3 Context Takeover 的内存账单

开启 Context Takeover 时，每个 `flate.Writer` 要常驻 **几百 KB** 内部哈希表与窗口内存，10 万并发连接光压缩状态就会吃掉几十 GB 内存！因此 `gorilla/websocket` 和 `coder/websocket` 普遍推荐开启 `no_context_takeover` 并用 `sync.Pool` 复用 `flate.Writer`（用 `Reset()` 复用）。

---

## 九、深度思考题

1. **在分片消息（Lab 3/5）叠加 `permessage-deflate` 时，RFC 7692 规定 `RSV1=1` 只能标在首帧上，后续 `OpContinuation` 帧的 `RSV1` 必须为 `0`，且整条消息拼完后才整体解压！** 为什么不能每个分片各自独立压缩、各自置 `RSV1=1`？
2. **思考 `sync.Pool` 复用 `flate.Writer`**：既然 `flate.NewWriter` 每次分配几百 KB 内部状态，如果 10 万条连接开启了 `no_context_takeover`，改用全局 `sync.Pool` 在每条消息发送瞬间借出一个 `flate.Writer`、用完 `Reset` 归还，内存占用可以从什么量级降到什么量级？
