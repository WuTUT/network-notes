# 初学者如何读懂 RFC 并写出协议代码：以 RFC 6455（WebSocket）为例的实战指南

> **为什么写这篇文档？**
> 几乎每个网络初学者打开人生第一份 RFC 时，反应都是一样的：满屏等宽英文字体、动辄 70~100 页、从第 1 页硬啃到第 10 页就头昏眼花，合上文档依然不知道第一行代码该从哪写起。
>
> **真相是：没有任何资深工程师是把 RFC 当小说从第 1 页顺着读到第 71 页的！**
> 读 RFC 是一门可以快速掌握的**工程拆解手艺**。本文以你手头的 **RFC 6455（The WebSocket Protocol，共 71 页）** 为活体标本，手把手教你：**怎么挑着读、怎么看懂 RFC 里的行话/位图/ABNF 语法，以及怎么把英文条款逐句翻译成 `if-else` 代码和单元测试**。

---

## 目录

1. [先破除心魔：RFC 不是教科书，而是「施工图纸 + 法律合同」](#1-先破除心魔rfc-不是教科书而是施工图纸--法律合同)
2. [读 RFC 前必备的 4 把工具钥匙（零突兀速查表）](#2-读-rfc-前必备的-4-把工具钥匙零突兀速查表)
3. [四步工程读法全景图：把 71 页 RFC 6455 砍成 20 页核心区](#3-四步工程读法全景图把-71-页-rfc-6455-砍成-20-页核心区)
4. [核心实战：手把手把 RFC 6455 原文翻译成代码与测试](#4-核心实战手把手把-rfc-6455-原文翻译成代码与测试)
   - [实战 1：读懂位图 + `MUST` 规则 → 翻译「二进制帧头解析」（Section 5.1 & 5.2）](#实战-1读懂位图--must-规则--翻译二进制帧头解析section-51--52)
   - [实战 2：读懂 ABNF + 校验清单 → 翻译「服务端握手」（Section 4.2）](#实战-2读懂-abnf--校验清单--翻译服务端握手section-42)
   - [实战 3：从纯英文段落里「抠」出状态机 → 翻译「分片与控制帧插队」（Section 5.4 & 5.5）](#实战-3从纯英文段落里抠出状态机--翻译分片与控制帧插队section-54--55)
5. [初学者读 RFC 最容易踩的 5 个大坑](#5-初学者读-rfc-最容易踩的-5-个大坑)
6. [立刻动手：15 分钟微实操检验你是否真的学会了](#6-立刻动手15-分钟微实操检验你是否真的学会了)
7. [可复用清单：以后读任何新 RFC（SOCKS5 / DNS / TLS / HTTP/2）的万能模板](#7-可复用清单以后读任何新-rfcsocks5--dns--tls--http2的万能模板)

---

## 1. 先破除心魔：RFC 不是教科书，而是「施工图纸 + 法律合同」

为什么你觉得 RFC「没有目的性、太长太难看」？因为你用**读教材/读博客的方式**去读了一份**工程合同**。

> **大白话类比：教材 vs RFC**
> - **技术教材 / 博客**（比如我们前面写的 [websocket_first_principles.md](websocket_first_principles.md)）：像**导游讲解**，负责告诉你「为什么修这座桥、风景在哪、整体长什么样」。
> - **RFC（Request for Comments）**：像**建筑施工蓝图 + 验收法律合同**。它必须极其严谨、滴水不漏地规定「螺丝直径必须是 8mm、承重梁不得少于 3 根、如果遇到 7 级风必须怎么处理」，这样全世界的两家公司（比如 Chrome 浏览器和你的 Go 服务端）各自闭门写代码，连上线却能严丝合缝地互通！

正因为 RFC 是「施工蓝图 + 合同」，它天生有三个特点：
1. **重复且啰嗦**：为了防止歧义，同一件事会在概述讲一遍、客户端要求讲一遍、服务端要求再讲一遍。
2. **充满非代码章节**：71 页的 RFC 6455 里，有相当大比例是历史背景、安全讨论、IANA 官方注册表、参考文献和致谢——**写代码时根本不用通读它们**。
3. **必须带着「任务目标」去查**：正确的姿势永远不是「先花三天把 71 页全读完再写代码」，而是**「先看导游图（教材/概述）建立全局观 → 带着具体模块任务去 RFC 里精准挖矿 → 读一节、写一节、测一节」**！

> **阅读载体小技巧（立刻提升 3 倍阅读体验）**：
> 你拿到的链接 `https://www.rfc-editor.org/info/rfc6455` 是信息索引页。打开正文时，**不要直接啃纯黑白色、满屏分页符的 `.txt` 原版**，推荐打开它的 **HTML 版**：
> - `https://datatracker.ietf.org/doc/html/rfc6455` 或 `https://www.rfc-editor.org/rfc/rfc6455.html`
> - 优势：左侧/顶部目录可一键跳转、章节引用可点击、高亮清晰，并且页面顶部会直接标注 **Errata（官方勘误）** 和 **Updated by（被哪些后续 RFC 补充了）**！

---

## 2. 读 RFC 前必备的 4 把工具钥匙（零突兀速查表）

读任何一份 IETF RFC，都会高频遇到以下 4 种「标准黑话」。花 5 分钟把这 4 张表认全，你就能看懂互联网 90% 的协议规范。

### 钥匙 1：RFC 2119 法律关键词（直接对应代码里的 `if-else`！）

几乎所有 RFC 的第 2 节都会声明「本文档中的全大写关键词按 RFC 2119 解释」。看到全大写单词时，你的大脑要立刻自动翻译成对应的代码动作：

| RFC 全大写关键词 | 真实含义 | 你写代码时该怎么做 |
| :--- | :--- | :--- |
| **`MUST`** / **`REQUIRED`** / **`SHALL`** | **绝对强制**，铁律 | 必须写进代码逻辑！违反时必须返回协议错误或断开连接，**并且一定要写单元测试覆盖**。 |
| **`MUST NOT`** / **`SHALL NOT`** | **绝对禁止**，红线 | 必须写防御性校验：`if 出现禁止情况 { return ErrProtocol }`。 |
| **`SHOULD`** / **`RECOMMENDED`** | **强烈建议**（除非你有极其充分的理由，否则照做） | 当成默认行为实现；可以留一个配置开关允许高级用户覆盖。 |
| **`SHOULD NOT`** / **`NOT RECOMMENDED`** | **强烈不建议** | 默认禁止，除非用户显式开启。 |
| **`MAY`** / **`OPTIONAL`** | **完全可选** | 第一版 MVP（最小可用原型）**直接跳过**！以后有空再加扩展。 |

> **关键细节**：只有**全大写**的 `MUST` 才是铁律，小写的 `must` 只是普通英语叙述。你甚至可以在浏览器里 `Ctrl+F` 搜索 `MUST` 来快速扫描一个章节的所有硬性编码需求！

### 钥匙 2：RFC 元数据黑话（看懂文档头部的 6 行字）

打开 RFC 6455 的第一页顶部，会看到类似 `Category: Standards Track`、`Updates: ...`、`Errata` 等字样：

| 术语 | 一句话大白话解释 |
| :--- | :--- |
| **Standards Track** | 正式互联网标准（可以放心按它实现）；如果是 `Informational` / `Experimental` 则只是科普或实验草案。 |
| **Obsoletes: RFC xxxx** | 「彻底废除旧版 RFC」，直接看当前这份就行，不用管旧版。 |
| **Updates: RFC xxxx** | 「给旧版打补丁」。例如 RFC 6455 顶部标着 `Updated by: RFC 7936, RFC 8307`，说明后来有小补丁，但主体仍是 RFC 6455。 |
| **Errata（勘误表）** | 发布后全世界工程师发现的印刷错别字或逻辑小 Bug 修正列表。**动手写代码前务必扫一眼 Verified（已确认）的 Errata！** |
| **Normative vs Informative** | **Normative（规范性）** = 强制要遵守的条款；**Informative（资料性）** = 仅作背景解释或举例子，不具强制力。 |
| **IANA Considerations** | 给互联网号码分配机构（IANA）看的参数登记表（比如把 `websocket` 登记为官方 Upgrade 名称），**写代码时只需查表里的常量值，正文直接跳过**。 |

### 钥匙 3：ASCII 位图阅读法（二进制协议的灵魂）

RFC 用纯文本画二进制数据包格式，最上面永远有一把 **32 比特（4 字节）的标尺**：

```text
 0                   1                   2                   3
 0 1 2 3 4 5 6 7 8 9 0 1 2 3 4 5 6 7 8 9 0 1 2 3 4 5 6 7 8 9 0 1
+-+-+-+-+-+-+-+-+-------+-+-------------+-------------------------------+
|F|R|R|R| opcode|M| Payload len |    Extended payload length    |
|I|S|S|S|  (4)  |A|     (7)     |             (16/64)           |
|N|V|V|V|       |S|             |   (if payload len==126/127)   |
| |1|2|3|       |K|             |                               |
+-+-+-+-+-+-+-+-+-------+-+-------------+ - - - - - - - - - - - - - - - +
```

**怎么看懂这把尺子（3 条死规矩）**：
1. **怎么读刻度**：第一行的 `0, 1, 2, 3` 是十位，第二行的 `0..9, 0..9, 0..9, 0, 1` 是个位，竖着拼起来就是 `0, 1, 2 ... 31`，代表 **1 行 = 32 bit = 4 字节**（`0..7` 是第 0 字节，`8..15` 是第 1 字节，`16..23` 是第 2 字节，`24..31` 是第 3 字节）。
2. **永远是大端序（Network Byte Order / Big-Endian）**：最左边的 `bit 0` 是该字节的**最高位（MSB，值 `0x80` = `1<<7`）**，最右边的 `bit 7` 是**最低位（LSB，值 `0x01`）**。多字节整数（如 16 位或 64 位长度）高位字节在前、低位字节在后（Go 里用 `binary.BigEndian`）。
3. **虚线 `- - -` 表示可选或变长字段**：只有当特定条件满足（例如 `MASK == 1` 或 `Payload len == 126`）时，这部分字节才会出现在电线上。

### 钥匙 4：ABNF 语法速查表（文本协议的正则表达式）

RFC 6455 在描述 HTTP 握手头和帧语法时，会用到一种叫 **ABNF（Augmented Backus-Naur Form，RFC 5234）** 的形式化语法。它其实就是**给协议看的「简化版正则表达式」**：

| ABNF 符号 | 含义 | RFC 6455 里的真实例子 | 大白话翻译 |
| :--- | :--- | :--- | :--- |
| `=` | 定义为 | `frame-fin = %x0 / %x1` | `frame-fin` 的取值是 0 或 1 |
| `/` | **或者（OR）** | `ws-scheme = "ws" / "wss"` | 要么是 `"ws"`，要么是 `"wss"` |
| `%xNN` | 十六进制值 | `%x0D %x0A`（即 `CRLF`） | 回车换行 `\r\n` |
| `%xNN-MM` | 十六进制区间 | `%x01-7D` | 1 到 125 之间的任意整数 |
| `*` / `n*m` | 重复次数（`0到无穷` / `n到m次`） | `4(OCTET)` 或 `1*token` | 严格 4 个字节 / 至少 1 个 token |
| `[ ... ]` | **可选（0 或 1 次）** | `[ frame-masking-key ]` | 掩码键是可选的 |
| `*( ... )` | 重复 0 次或多次 | `*( "," OWS token )` | 后面可以跟 0 个或多个逗号分隔的 token |

---

## 3. 四步工程读法全景图：把 71 页 RFC 6455 砍成 20 页核心区

现在，我们把 **「四步工程读法」** 直接套用在 71 页的 RFC 6455 上！

### 第一步：用 10 分钟画「红黄绿章节导航地图」（别按页码顺序读！）

打开 RFC 6455 的目录（Table of Contents），你会看到它共有 **13 个大章**。但作为第一次手写 WebSocket 的实现者，你根本不需要全看——用红黄绿三色一划，**71 页瞬间只剩 ~20 页核心必读区**：

| 优先级 | RFC 6455 章节 | 章节标题 | 页数占比 | 为什么归这一类 & 怎么读 |
| :--- | :--- | :--- | :--- | :--- |
| 🟢 **第 1 顺位（先建立全局观）** | **Section 1.3** | Opening Handshake (Overview) | ~3 页 | 10 分钟看懂握手长什么样（带完整的真实 HTTP 样例！）。 |
| 🟢 **第 2 顺位（核心数据结构）** | **Section 5.1 ~ 5.8** | Data Framing（帧格式、掩码、分片、控制帧、例子） | ~13 页 | **全书含金量最高！**先写帧编解码器，立刻就能写出第一个可运行的单元测试。 |
| 🟢 **第 3 顺位（精确握手校验）** | **Section 4.1 & 4.2** | Client / Server Handshake Requirements | ~10 页 | 写服务端就精读 `4.2`，写客户端就精读 `4.1`，逐条把 `MUST` 变成校验代码。 |
| 🟢 **第 4 顺位（收发与关闭）** | **Section 6 & 7.1 ~ 7.4** | Sending/Receiving Data & Closing the Connection | ~8 页 | 搞清消息收发流程、Close 握手状态机和 `1000~4999` 状态码定义。 |
| 🟢 **第 5 顺位（错误处理）** | **Section 8** | Error Handling | ~1 页 | 很短，说明 UTF-8 非法字节怎么处理。 |
| 🟡 **按需查阅（写完 MVP 再看）** | **Section 1.1~1.2, 1.4~1.9** | Background, Design Philosophy, Security Model | ~8 页 | 我们上一篇第一性原理文档已经帮你把精华消化了，有兴趣再回头对照。 |
| 🟡 **按需查阅** | **Section 3** | WebSocket URIs (`ws://`, `wss://`) | ~2 页 | 写客户端 URL 解析（默认端口 80/443、禁止 `#fragment`）时翻一下。 |
| 🟡 **按需查阅** | **Section 9** | Extensions（扩展框架） | ~3 页 | 做完基础版、准备加 `permessage-deflate` 时再看。 |
| 🟡 **上线前必看** | **Section 10** | Security Considerations | ~6 页 | 写完核心功能后精读一遍，核对 Origin、Masking、DoS 防护有没有漏。 |
| ⚪ **初次实现直接跳过** | **Section 2, 11, 12, 13** | Conformance, IANA Considerations, Acknowledgements, References | ~17 页 | 法律声明、参数登记表、致谢和参考文献，**一页都不用通读！** |

> **震撼的发现**：
> 1. 你的**阅读顺序 ≠ 文档页码顺序**！写代码最顺手的顺序是：**`1.3`（看样例） → `5.2 + 5.7`（先做帧编解码并拿官方样例测通） → `4.2`（做服务端握手） → `5.3~5.6`（补掩码、分片、控制帧） → `7.1 + 7.4`（补优雅关闭） → `10`（安全复查）**。
> 2. 这样安排的好处是：**你读完前 10 页核心内容就能立刻写出可运行、可测试的代码**，彻底消灭「干读 70 页不知道在干嘛」的挫败感！

---

## 4. 核心实战：手把手把 RFC 6455 原文翻译成代码与测试

光讲方法论不够，下面我们直接从 RFC 6455 里截取 **3 段最具代表性的真实规范原文**，完整演示资深工程师脑子里「**读原文 → 圈关键词 → 拆边界 → 写代码 → 写测试**」的全过程！

---

### 实战 1：读懂位图 + `MUST` 规则 → 翻译「二进制帧头解析」（Section 5.1 & 5.2）

#### 第一步：看 RFC 5.2 的原文摘录（重点圈出全大写关键词）

> **RFC 6455 Section 5.2（节选）**：
> - `FIN`: 1 bit. Indicates that this is the final fragment in a message.
> - `RSV1, RSV2, RSV3`: 1 bit each. **MUST** be 0 unless an extension is negotiated that defines meanings for non-zero values. If a nonzero value is received and none of the negotiated extensions defines the meaning of such a nonzero value, the receiving endpoint **MUST** *Fail the WebSocket Connection*.
> - `Payload length`: 7 bits, 7+16 bits, or 7+64 bits. ... If 127, the following 8 bytes interpreted as a 64-bit unsigned integer (**the most significant bit MUST be 0**) are the payload length.
> - **Section 5.1**：A server **MUST** close the connection upon receiving a frame that is not masked.

#### 第二步：把每一句规范拆解成「编码任务清单」

你拿一张草稿纸（或代码注释），把上面 4 句话变成 4 条明确的工程契约：
1. **读第 0 字节 `b0`**：
   - `FIN = (b0 & 0x80) != 0`（取最高位 bit 0）
   - `RSV = b0 & 0x70`（取 bit 1~3）→ **校验规则**：在没启用扩展时，如果 `RSV != 0`，立刻报错 `ErrProtocol`！
   - `Opcode = b0 & 0x0F`（取低 4 位 bit 4~7）
2. **读第 1 字节 `b1`**：
   - `Masked = (b1 & 0x80) != 0` → **校验规则**：如果我是服务端且 `!Masked`，立刻报错 `ErrProtocol`！
   - `Len7 = b1 & 0x7F`（取低 7 位）
3. **三档变长长度读取**：
   - `Len7 <= 125`：长度直接是 `uint64(Len7)`
   - `Len7 == 126`：再读 2 字节大端 `uint16`
   - `Len7 == 127`：再读 8 字节大端 `uint64` → **校验规则**：最高位必须为 0（即 `length & (1 << 63) != 0` 就报错！）
4. **读取 4 字节掩码键**：如果 `Masked == true`，再读 4 字节 `MaskKey`。

#### 第三步：直接落地成清晰可读的 Go 代码

```go
type FrameHeader struct {
	FIN     bool
	RSV     byte // bit 6..4
	Opcode  byte
	Masked  bool
	Length  uint64
	MaskKey [4]byte
}

// ReadFrameHeader 严格按 RFC 6455 Section 5.1 & 5.2 解析帧头
func ReadFrameHeader(r io.Reader, isServer bool) (FrameHeader, error) {
	var h FrameHeader
	var buf [2]byte
	if _, err := io.ReadFull(r, buf[:]); err != nil {
		return h, err
	}

	// 对应位图 Byte 0: |FIN(1)|RSV1-3(3)|Opcode(4)|
	h.FIN = (buf[0] & 0x80) != 0
	h.RSV = buf[0] & 0x70
	h.Opcode = buf[0] & 0x0F

	// [RFC 5.2 MUST]: 未协商扩展时 RSV 必须为 0
	if h.RSV != 0 {
		return h, errors.New("protocol error: non-zero RSV bits without extension")
	}

	// 对应位图 Byte 1: |MASK(1)|Payload len(7)|
	h.Masked = (buf[1] & 0x80) != 0
	// [RFC 5.1 MUST]: 服务端收到未掩码帧必须断开（客户端收到掩码帧同理）
	if isServer && !h.Masked {
		return h, errors.New("protocol error: client frame MUST be masked")
	}
	if !isServer && h.Masked {
		return h, errors.New("protocol error: server frame MUST NOT be masked")
	}

	len7 := buf[1] & 0x7F
	switch len7 {
	case 126:
		var ext [2]byte
		if _, err := io.ReadFull(r, ext[:]); err != nil {
			return h, err
		}
		h.Length = uint64(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err := io.ReadFull(r, ext[:]); err != nil {
			return h, err
		}
		h.Length = binary.BigEndian.Uint64(ext[:])
		// [RFC 5.2 MUST]: 64位长度的最高位(MSB)必须为 0
		if h.Length&(1<<63) != 0 {
			return h, errors.New("protocol error: 64-bit length MSB MUST be 0")
		}
	default:
		h.Length = uint64(len7)
	}

	if h.Masked {
		if _, err := io.ReadFull(r, h.MaskKey[:]); err != nil {
			return h, err
		}
	}
	return h, nil
}
```

#### 第四步：顺手把 RFC 5.7 的「官方样例」直接抄成单元测试！
> **宝藏技巧**：RFC 6455 **Section 5.7（Examples）** 直接送了你 5 组带十六进制字节的标准测试向量！比如：
> - 服务端发 `"Hello"`（无掩码）：`0x81 0x05 0x48 0x65 0x6c 0x6c 0x6f`
> - 客户端发 `"Hello"`（有掩码）：`0x81 0x85 0x37 0xfa 0x21 0x3d 0x7f 0x9f 0x4d 0x51 0x58`
> - 256 字节二进制帧（`len=126`）：`0x82 0x7e 0x01 0x00 ...`
> - 65536 字节二进制帧（`len=127`）：`0x82 0x7f 0x00 0x00 0x00 0x00 0x00 0x01 0x00 0x00 ...`
>
> 把这些官方十六进制字节直接喂给你的 `ReadFrameHeader`，再加上上面每一条 `MUST` 的反例测试（`RSV=1`、服务端收到 `MASK=0`、64 位最高位为 `1`），**你的代码就天然和 RFC 100% 对齐了！**

---

### 实战 2：读懂 ABNF + 校验清单 → 翻译「服务端握手」（Section 4.2）

#### 第一步：看 RFC 4.2.1 的原文摘录（注意极其狡猾的措辞细节！）

> **RFC 6455 Section 4.2.1（节选）**：
> 1. An HTTP/1.1 or higher GET request, including a "Request-URI" ...
> 2. A |Host| header field containing the server's authority.
> 3. An |Upgrade| header field containing the value "websocket", treated as an **ASCII case-insensitive** value.
> 4. A |Connection| header field that **includes the token "Upgrade"**, treated as an **ASCII case-insensitive** value.
> 5. A |Sec-WebSocket-Key| header field with a base64-encoded value that, **when decoded, is 16 bytes in length**.
> 6. A |Sec-WebSocket-Version| header field, with a value of **13**.

#### 第二步：为什么老手一定要看原文？看懂这 3 个极易写错的细节！

如果你只看二手博客，90% 会踩进下面这 3 个坑，而精读 RFC 原文 1 分钟就能完美避开：

1. **陷阱 1：`Connection` 头用的是 `includes the token "Upgrade"`，而不是 `equals "Upgrade"`！**
   - *错误写法*：`strings.ToLower(r.Header.Get("Connection")) == "upgrade"`
   - *真实世界*：Firefox 浏览器发送的是 `Connection: keep-alive, Upgrade`！用 `==` 判断会直接把所有 Firefox 用户拒之门外！
   - *正确写法*：按逗号拆分（还要兼容多个同名的 `Connection` Header 行），去掉空格后检查其中是否**包含**不区分大小写的 `"upgrade"` token。
2. **陷阱 2：`Sec-WebSocket-Key` 要求「Base64 解码后长度必须严格等于 16 字节」**
   - 很多人只判断 `key != ""`，结果遇到畸形长度或非法 Base64 字符没拦住。
   - *正确写法*：调用 `base64.StdEncoding.DecodeString(key)`，确认 `err == nil && len(decoded) == 16`。
   - **同时注意 Section 4.2.2**：计算 `Sec-WebSocket-Accept` 时，是拿**原始未解码的字符串**去拼接 GUID (`key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"`)，再做 SHA-1 和 Base64！
3. **陷阱 3：`Sec-WebSocket-Version != 13` 时不能随便回 400**
   - Section 4.4 明确规定：如果客户端传了不支持的版本号，服务端 **MUST** 返回 `426 Upgrade Required`，并在响应头里附带 `Sec-WebSocket-Version: 13` 告诉对方「我只支持 13」。

你看——**读 RFC 原文的核心价值，就是把「大概齐的理解」变成「经得起各种浏览器和边缘测试的精确代码」**。

---

### 实战 3：从纯英文段落里「抠」出状态机 → 翻译「分片与控制帧插队」（Section 5.4 & 5.5）

RFC 里的很多核心逻辑不是用代码写的，而是用**纯英文散文**描述的。怎么把散文变成代码？**秘诀：画「当前状态 × 输入事件 → 动作 & 下一状态」表格！**

#### 原文摘录（RFC 6455 Section 5.4 & 5.5）
> - An unfragmented message consists of a single frame with the FIN bit set and an opcode other than 0.
> - A fragmented message consists of a single frame with the FIN bit clear and an opcode other than 0, followed by zero or more frames with the FIN bit clear and the opcode set to 0, and terminated by a single frame with the FIN bit set and an opcode of 0.
> - Control frames (see Section 5.5) **MAY** be injected in the middle of a fragmented message. Control frames themselves **MUST NOT** be fragmented.
> - All control frames **MUST** have a payload length of 125 bytes or less and **MUST NOT** be fragmented.

#### 把上面 4 句英文散文直接「压扁」成一张状态转换表

先识别出只有 **2 个核心状态**：`IDLE`（空闲，没有正在拼装的消息）和 `IN_FRAG`（正在拼装一条未完成的分片消息）。
再识别出收到的帧只有 **4 种输入事件**（判断控制帧的秘诀在 Section 5.2：最高位为 1，即 `opcode & 0x08 != 0`）：

| 当前状态 | 收到帧类型 | 合法？ | 动作 & 下一状态 |
| :--- | :--- | :--- | :--- |
| **任意状态** | **控制帧**（`opcode >= 0x8`）且 `FIN=0` 或 `len > 125` | ❌ 非法 | 返回 `1002 Protocol Error`（违反 `MUST NOT be fragmented` / `<= 125`） |
| **任意状态** | **合法控制帧**（`opcode >= 0x8`, `FIN=1`, `len <= 125`） | ✅ 合法 | 立即处理 Ping/Pong/Close，**保持当前状态不变！**（不碰分片缓冲） |
| `IDLE` | **数据帧**（`Text/Binary`）且 `FIN=1` | ✅ 合法 | 直接交付完整消息 → 保持 `IDLE` |
| `IDLE` | **数据帧**（`Text/Binary`）且 `FIN=0` | ✅ 合法 | 记录消息类型、写入分片缓冲 → 转入 `IN_FRAG` |
| `IDLE` | **续片帧**（`Continuation = 0x0`） | ❌ 非法 | 没开始就续片？返回 `1002 Protocol Error` |
| `IN_FRAG` | **数据帧**（`Text/Binary`） | ❌ 非法 | 上一条还没结束就开新消息？返回 `1002 Protocol Error` |
| `IN_FRAG` | **续片帧**（`0x0`）且 `FIN=0` | ✅ 合法 | 追加到分片缓冲 → 保持 `IN_FRAG` |
| `IN_FRAG` | **续片帧**（`0x0`）且 `FIN=1` | ✅ 合法 | 追加并交付完整消息、清空缓冲 → 转回 `IDLE` |

**奇迹发生了**：4 段绕口的英文散文，一旦变成上面这张 8 行表格，你用 25 行 `switch / if` 就能一次写对，一个边界都不漏！

---

## 5. 初学者读 RFC 最容易踩的 5 个大坑

1. **大坑 1：试图「先通读完 71 页，再建第一个 `.go` 文件」**
   - *后果*：读到第 20 页就忘了第 4 页，耐心耗尽弃坑。
   - *正解*：**垂直切片（Vertical Slice）读法**——只读 5.2 节写完 `ReadFrame`，立刻跑通测试；再读 4.2 节写完握手，立刻用浏览器连上；再读 5.4/5.5 补分片和控制帧。每 1~2 小时就有正反馈！
2. **大坑 2：跳过 `Errata`（勘误表）和 `Updates`**
   - *后果*：对着原文里的一个小笔误百思不得其解。
   - *正解*：在 `https://www.rfc-editor.org/info/rfc6455` 页面点一下 **View Errata**，只看状态为 `Verified` 的那几条，3 分钟排雷。
3. **大坑 3：把 `SHOULD` 当成「无所谓」，把 `MAY` 当成「必须做」**
   - *后果*：浪费两周去写完全可选的复杂扩展，却忽略了 `SHOULD` 级别的实用建议（比如优雅关闭超时）。
   - *正解*：第一版只死磕 `MUST` / `MUST NOT` + 核心 `SHOULD`，所有 `MAY` 全部标上 `// TODO: optional` 先放一边。
4. **大坑 4：忽视 RFC 里的「协议术语斜体动作」**
   - RFC 6455 里经常出现带下划线或斜体的词组，比如 *Fail the WebSocket Connection* 或 *Close the WebSocket Connection*。它们**不是随便的英语表达，而是有精确定义的函数名**！
   - 遇到这种固定短语，立刻 `Ctrl+F` 搜它定义的地方（在 Section 7.1.7），你会发现它明确写着「客户端该如何、服务端该如何、要不要先发 Close 帧」。
5. **大坑 5：只靠自己手写 3 个测试就以为「符合 RFC」了**
   - 自己写代码又自己写测试，容易陷入「自己验证自己的误解」。
   - **正解**：对 WebSocket 而言，业界有免费的终极裁判——**Autobahn|Testsuite**（专门把 RFC 6455 的每一条 `MUST` 写成了 500+ 个自动测试用例），连上去一跑，哪条 RFC 没读细，直接给你标红指到具体章节！

---

## 6. 立刻动手：15 分钟微实操检验你是否真的学会了

遵循四段式实操法，现在就打开你拿到的 RFC 6455，做一次 **15 分钟「精准挖矿」小练习**（不用写大项目，只练查证能力）：

- **① 我们在做什么**：模拟你在手写 WebSocket 时遇到了 3 个真实开发疑问，带着问题直接去 RFC 6455 HTML 版里查出官方唯一标准答案。
- **② 为什么这么做**：体验「带着目的查 RFC」和「盲目从头通读」的天壤之别。
- **③ 怎么操作**：打开 `https://datatracker.ietf.org/doc/html/rfc6455`，用 `Ctrl+F` 和左侧目录在 15 分钟内回答下面 3 个问题：
  1. **问题 A（查 Close 帧边界）**：如果客户端发来一个 `Close` 帧，但它的载荷长度恰好是 **1 字节**，这是合法的吗？如果不合法，规范在哪一节说的？
  2. **问题 B（查 Ping/Pong 规则）**：如果客户端连续发了 3 个 `Ping` 帧（载荷分别是 `"1"`、`"2"`、`"3"`），服务端还没来得及回复前 2 个，服务端必须回 3 个 `Pong` 吗，还是可以只回最新的 `"3"`？在哪一节？
  3. **问题 C（查 URL 规则）**：WebSocket 的连接地址允许带 `#fragment`（例如 `ws://example.com/chat#room1`）吗？在哪一节？
- **④ 你应该找到的答案（查完再核对！）**：
  1. **答案 A**：**非法！** 在 **Section 5.5.1 (Close)** 明确写着：如果 Close 帧有 body，前 2 个字节 **MUST** 是无符号大端状态码，因此合法载荷长度只能是 `0` 字节，或者 `>= 2` 字节，绝不能是 `1` 字节。
  2. **答案 B**：**允许只回最新的一个！** 在 **Section 5.5.2 (Ping)** 写着：*"If an endpoint receives a Ping frame and has not yet sent Pong frame(s) in response to previous Ping frame(s), the endpoint MAY elect to send a Pong frame for only the most recently processed Ping frame."*（注意关键词 `MAY`！）
  3. **答案 C**：**绝对禁止！** 在 **Section 3 (WebSocket URIs)** 写着：*"Fragment identifiers are meaningless in the context of WebSocket URIs and MUST NOT be used on these URIs."*

如果你能在 10~15 分钟内顺利查到这 3 处原文，恭喜你——**你已经正式跨过了读 RFC 的心理门槛！**

---

## 7. 可复用清单：以后读任何新 RFC（SOCKS5 / DNS / TLS / HTTP/2）的万能模板

以后你学习本仓库的 SOCKS5（RFC 1928）、DNS（RFC 1035）、TLS 1.3（RFC 8446）或 HTTP/2（RFC 9113）时，直接套用下面这套 **6 步万能标准操作流程（SOP）**：

- [ ] **Step 1：先看 1 篇好教材建立大白话心智模型**，再打开 RFC 的 HTML 版（`datatracker.ietf.org/doc/html/rfcXXXX`）。
- [ ] **Step 2：先扫页面顶部元数据**——确认它是 `Standards Track`、没有被 `Obsoleted by`、顺手扫一眼 `Verified Errata`。
- [ ] **Step 3：对着目录做红黄绿分级**——划掉 IANA / 致谢 / 参考文献，标出核心的「报文格式（Framing/Wire Format）」「状态机/握手（Handshake/State Machine）」「错误处理（Error Handling）」三块。
- [ ] **Step 4：先找 ASCII 位图和 ABNF**——直接在代码里建出对应的 Struct 结构体，并把 RFC 里的 Examples 抄成第一批单元测试。
- [ ] **Step 5：逐节扫描全大写 `MUST` / `MUST NOT`**——每看到一条就写一行 `if` 校验 + 一个反向单测；把散文流程压扁成「状态 × 事件」转换表；把 `MAY` 全部延后到 MVP 之后。
- [ ] **Step 6：读完一节、写完一节、测通一节**——全部核心跑通后，最后通读一遍 `Security Considerations` 补齐防线。
