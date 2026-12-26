# Step 4：为什么“只加密”远远不够？—— 从比特翻转攻击到 AEAD（AES-GCM）

> 本节是密码学微型系列的**收官之作**：  
> 你将先亲手**攻破**自己刚在 Step 3 + Step 2 造出来的 **AES-128-CTR**，再亲手用 **HMAC-SHA256** 把它升级成牢不可破的 **Encrypt-then-MAC（自研 AEAD）**，最后直通 Go 标准库 **`AES-GCM`**，无缝对接 Mini-Gateway **Lab 3（AEAD 加密隧道）**！

---

## 0. 痛点先行：AES-128-CTR 已经够强了，还有什么漏洞？

在 Step 3 结尾，你用自己手写的 AES-128 拼上 Step 2 的 CTR，造出了一个和 Go 标准库逐字节一致的 **AES-128-CTR** 加密器。

它完美保证了 **机密性（Confidentiality）** —— 攻击者截获密文后，完全看不懂你在发什么。  
但密码学里有另一个同样致命的维度叫 **完整性（Integrity）** —— **攻击者看不懂密文，但他能不能偷偷改掉你的密文？**

答案是：**在纯 CTR（或纯 CBC）下，攻击者不仅能改，还能指哪打哪、精准篡改，而且服务端完全蒙在鼓里！**

### 文件地图

| 文件 | 角色 | 说明 |
| :--- | :--- | :--- |
| [`aead.go`](aead.go) | **你的工作区** | 4 个微步骤对应的 6 个函数存根：`TamperCTR`、`HMACSHA256`、`SealEtM/OpenEtM`、`SealAESGCM/OpenAESGCM`。 |
| [`aead_test.go`](aead_test.go) | **分步验收测试** | 复用你 Step 2 的 `CryptCTR` 和 Step 3 的 `NewAES128`，逐关验收 4.1 ~ 4.4。 |

---

## Step 4.1：亲手攻破自己的 AES-128-CTR（比特翻转攻击）

### 原理精讲

假设你用自己手写的 AES-128-CTR 加密了一条银行转账指令：
```text
明文 M = "pay=0010&to=alice"
          0123 4567 89...
               ▲
           金额在下标 4..7
```

回顾一下 CTR 的加密公式：
$$C = M \oplus S \qquad (\text{其中 } S \text{ 是攻击者不知道的密钥流})$$

现在攻击者截获了密文 `C`。他**完全不知道密钥 `Key`，也不知道密钥流 `S`**，但他知道协议里下标 `4..7` 是金额 `"0010"`，想偷偷改成 **`"9990"`**！

他只需要在密文的第 `4..7` 字节上异或一个差值 $\Delta = \texttt{"0010"} \oplus \texttt{"9990"}$：
$$C' = C \oplus \Delta$$

看看银行服务端拿到被篡改的 $C'$ 后，用真密钥正常解密会发生什么：
$$M' = C' \oplus S = (M \oplus S \oplus \Delta) \oplus S = M \oplus \Delta = \texttt{"pay=9990\&to=alice"}$$

- **不需要密钥！**
- **不破坏其他任何字节！**
- **服务端解密完全不报错，直接把 9990 块转出去了！**

*(放在代理/虚拟网络隧道 场景里也一样：攻击者可以把你加密代理请求的 `Host` 域名或目标端口精准改成恶意服务器！)*

### 动手写代码

在 [`aead.go`](aead.go) 中实现 `TamperCTR(ciphertext []byte, offset int, knownPlain, targetPlain []byte) []byte`（记住先拷贝一份 `ciphertext`，不要原地修改）。

运行测试，亲眼看自己攻破自己的 AES-128-CTR：

```bash
go test -v ./crypto/step04_aead -run TestCTRBitFlipping
```

---

## Step 4.2：给消息贴上防伪封条 —— 手写 HMAC-SHA256

> 📖 **延伸深度教材**：想彻底搞懂「Hash vs MAC vs 数字签名」「SHA-256 长度扩展攻击图示」「为什么不能用后缀拼接或变长 CBC-MAC」「为什么 HMAC 要两层哈希 + 64 字节对齐 + `0x36/0x5c`」以及「HMAC vs GHASH vs Poly1305」，强烈建议先读 [**MAC 与 HMAC 深度专题 (`MAC_DEEP_DIVE.md`)**](MAC_DEEP_DIVE.md)！

### 原理精讲

要防止密文被篡改，必须给消息附带一个 **MAC（Message Authentication Code，消息认证码）** —— 一段由「共享密钥 + 消息内容」算出来的防伪标签（Tag）。收到消息后重新算一遍 Tag，只要路上被改了哪怕 1 个 bit，Tag 就会雪崩式变化，当场识破！

> **为什么不能直接算 `SHA256(key || msg)`？**  
> 因为 SHA-256 内部采用按块迭代结构（Merkle-Damgård），存在著名的 **长度扩展攻击（Length Extension Attack）**：攻击者即使不知道 `key`，只要知道 `SHA256(key || msg)` 和 `len(key || msg)`，就能直接以这个哈希值为中间状态继续往后灌数据，合法伪造出 `SHA256(key || msg || padding || 恶意后缀)`！

业界标准解法是 **HMAC（RFC 2104）**，它用「内外两层哈希」彻底封死了长度扩展攻击，公式极其简洁：

$$\text{HMAC}(K, m) = \text{SHA256}\Bigl((K' \oplus \text{opad}) \;\|\; \text{SHA256}\bigl((K' \oplus \text{ipad}) \;\|\; m\bigr)\Bigr)$$

**拆成 4 步（仅需 `crypto/sha256`，总计约 20 行代码）：**
1. **把密钥规范化为 64 字节 `K'`（SHA-256 的内部块大小 `blockSize = 64`）**：
   - 如果 `len(key) > 64`：先算 `sum := sha256.Sum256(key)` 压缩成 32 字节，再复制到 64 字节数组前 32 位（后 32 位自然是 `0x00`）；
   - 如果 `len(key) <= 64`：直接复制到 64 字节数组前部，右侧补 `0x00`。
2. **构造内外填充密钥**：
   - `ipadKey[i] = K'[i] ^ 0x36`（`i = 0..63`）
   - `opadKey[i] = K'[i] ^ 0x5c`（`i = 0..63`）
3. **算内层哈希**：`inner := sha256.New()` → 写入 `ipadKey` → 写入 `msg` → 拿到 32 字节 `innerHash`。
4. **算外层哈希**：`outer := sha256.New()` → 写入 `opadKey` → 写入 `innerHash` → 输出最终 32 字节 Tag！

### 动手写代码

在 [`aead.go`](aead.go) 中实现 `HMACSHA256(key, msg []byte) []byte`（不要偷懒调 `crypto/hmac` 哦，用 `crypto/sha256` 自己写！）。

运行测试，与 Go 标准库 `crypto/hmac` 逐字节对拍：

```bash
go test -v ./crypto/step04_aead -run TestHMACSHA256
```

---

## Step 4.3：组装你自己的 AEAD —— Encrypt-then-MAC

### 原理精讲

现在我们手里全都是**自己亲手造的零件**：
- **加密**：Step 3 手写的 `step03_aes.NewAES128` + Step 2 手写的 `step02_modes.CryptCTR`
- **认证**：Step 4.2 手写的 `HMACSHA256`

把它们组装成一套真正安全的 **AEAD（Authenticated Encryption with Associated Data，带关联数据的认证加密）**，必须遵守 3 条铁律：

1. **必须用「Encrypt-then-MAC（先加密，再对密文算 MAC）」**  
   - **封装（`SealEtM`）**：先加密得到 `ciphertext`，再算 `tag`，输出 `ciphertext || tag`（末尾拼 32 字节 Tag）。
   - **解封（`OpenEtM`）**：**先切出末尾 32 字节 `tag`，重新计算期望 `expectedTag`，用 `subtle.ConstantTimeCompare` 恒定时间比对！** 只要不等，直接返回 `ErrAuthFailed`——**连解密函数都不调用**（彻底终结 Padding Oracle 和 CTR 比特翻转！）。

2. **把 `IV` 和 `AAD` 也算进 MAC 里！**  
   > **什么是 AAD（Additional Authenticated Data，关联数据）？**  
   > 在代理/虚拟网络隧道 协议（比如 **Lab 3** 的分帧隧道）里，帧头信息（帧长度、流 ID、协议版本号）必须**明文传输**，否则接收方连怎么切包都不知道；但这些明文头又**绝对不能被中间人篡改**！  
   > **AAD 的意思就是：我不加密你，但我把你一起算进 Tag 里保护——谁敢改帧头 1 个 bit，整帧直接拒收！**

3. **拼接防歧义（附带长度字段）**  
   如果直接算 `HMAC(iv || aad || ciphertext)`，那么 `(aad="ab", ct="c")` 和 `(aad="a", ct="bc")` 拼出来一模一样！  
   解决办法（也是真实 AES-GCM 里 GHASH 的做法）：在末尾追加 `aad` 和 `ciphertext` 的 8 字节大端长度（`binary.BigEndian.PutUint64`）：
   $$\text{macInput} = \text{iv} \;\|\; \text{aad} \;\|\; \text{ciphertext} \;\|\; \text{uint64BE}(\text{len(aad)}) \;\|\; \text{uint64BE}(\text{len(ciphertext)})$$

### 动手写代码

在 [`aead.go`](aead.go) 中实现 `SealEtM` 和 `OpenEtM`（记得用 `subtle.ConstantTimeCompare` 比对 Tag，且记得复用你自己的 `step03_aes.NewAES128` 和 `step02_modes.CryptCTR`！）。

运行测试，看你刚写的 Encrypt-then-MAC 当场把 Step 4.1 的比特翻转攻击、AAD 篡改、IV 篡改、Tag 篡改全部拦下：

```bash
go test -v ./crypto/step04_aead -run TestEncryptThenMAC
```

---

## Step 4.4：直通 Mini-Gateway Lab 3 —— 标准库 `AES-GCM`

### 原理精讲

恭喜！你刚刚亲手拼出的 **`AES-CTR + HMAC-SHA256`（Encrypt-then-MAC）**，其实已经具备了现代工业级 AEAD 的完整灵魂。

那为什么 **Mini-Gateway Lab 3**（以及 HTTPS/TLS 1.3、AEAD 分帧隧道、WireGuard）都直接用 **`AES-GCM`**（或 `ChaCha20-Poly1305`），而不是自己手拼 `AES-CTR + HMAC`？

把 **你的 EtM** 和 **AES-GCM** 并排对比，一目了然：

| 维度 | 你手写的 Encrypt-then-MAC | 现代标准 **AES-GCM** |
| :--- | :--- | :--- |
| **加密部分** | **AES-CTR** | **一模一样！也是 AES-CTR！** |
| **认证部分** | HMAC-SHA256（32 字节 Tag） | **GHASH**（基于 $GF(2^{128})$ 多项式乘法，16 字节 Tag，有 CPU 硬件指令 `PCLMULQDQ` 加速） |
| **密钥数量** | 需要 2 把独立密钥（`encKey` + `macKey`） | **只需 1 把密钥**（内部自动派生 GHASH 子密钥 $H = E_K(0)$） |
| **Nonce 长度** | 16 字节 IV | **12 字节 Nonce**（内部自动拼 4 字节块内 Counter，刚好 16 字节） |
| **Go 标准库接口** | 自己维护拼接细节 | 统一封装为 `cipher.AEAD`（`Seal` / `Open`） |

> **牢记 Lab 3 最致命的一条红线：AES-GCM 绝对不能在同密钥下复用 Nonce！**  
> 在纯 CTR 里复用 Nonce 会触发 Step 2.5 的明文异或泄露（Two-Time Pad）；而在 **AES-GCM** 里复用 Nonce 更灾难——除了泄露明文，攻击者还能通过解一个多项式方程**直接算出 GHASH 的认证密钥 $H$**，从此可以**任意伪造带合法 Tag 的假密文**！  
> 这就是为什么 Lab 3 里每个方向必须维护严格单调递增的 Nonce 计数器！

### 动手写代码

在 [`aead.go`](aead.go) 中用 Go 标准库 `crypto/aes` + `crypto/cipher.NewGCM` 实现 `SealAESGCM` 和 `OpenAESGCM`：
- `aes.NewCipher(key)` → `cipher.NewGCM(block)`
- 校验 `len(nonce) == gcm.NonceSize()`（12 字节）
- 加密：`gcm.Seal(nil, nonce, plaintext, aad)`
- 解密：`gcm.Open(nil, nonce, sealed, aad)`（如果失败，返回 `ErrAuthFailed`）

运行最后一个测试，正式收官整个密码学系列：

```bash
go test -v ./crypto/step04_aead -run TestAESGCM
```

---

## 全系列通关检验

一次性跑通你从头到尾手写的全部 4 关密码学代码：

```bash
go test -v ./crypto/...
```

全部绿灯后，回头看看你走过的路：  
**比特级 Feistel（DES）→ 分组工作模式（ECB / CBC / CTR）→ 字节级 SPN（纯手写 AES-128 + CTR）→ 比特翻转攻击 → HMAC-SHA256 → Encrypt-then-MAC → AES-GCM**。

现在再打开 [Mini-Gateway Lab 3：AEAD 加密隧道与多路复用](../../netstack/lab03_tunnel/README.md)，里面的每一个字节、Nonce、AAD、Tag 和 `cipher.AEAD`，对你来说已经完全没有黑盒了！

---

## 名词速查表（Glossary）

| 术语 | 一句话大白话 |
| :--- | :--- |
| **比特翻转攻击（Bit-flipping）** | 利用 CTR/CBC 的异或线性性质，在不知道密钥的情况下精准篡改解密后的明文内容。 |
| **MAC（消息认证码）** | 带密钥的防伪校验和，确保消息在传输过程中 1 bit 都没被改动过。 |
| **HMAC** | 用内外两层哈希构造的标准 MAC（RFC 2104），彻底免疫哈希长度扩展攻击。 |
| **Encrypt-then-MAC** | 先加密、再对密文计算 MAC；解密时先恒定时间验签、通过后再解密，是最安全的组合方式。 |
| **AAD（关联数据）** | 不加密（明文传输）、但纳入认证标签保护的协议头/元数据。 |
| **AEAD（认证加密）** | 同时提供「机密性（看不懂）」和「完整性（改不动）」的现代标准加密原语（如 `AES-GCM`、`ChaCha20-Poly1305`）。 |
| **AES-GCM** | `AES-CTR` 加密 + `GHASH` 认证的合体，现代代理与 TLS 1.3 的绝对主力，严禁同密钥复用 12 字节 Nonce。 |
