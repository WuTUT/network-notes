# Step 2：分组工作模式（ECB → CBC → CTR）

> 本节目标：**把你在 Step 1 亲手写的 8 字节 DES 引擎，升级成能加密任意长度消息的实用加密系统。**  
> 依然采用 **5 个微步骤（2.1 ~ 2.5）**，看一小节原理 → 写一个函数 → 跑一次定向测试（直接和 Go 标准库 `crypto/cipher` 对拍，并亲眼在终端里看到 ECB 翻车现场和 CTR Nonce 复用漏洞！）。

---

## 0. 上一步留下的痛点：真实消息不是 8 字节！

你在 Step 1 已经做出了一个完美的单块加密引擎 `EncryptBlock(block, key)`。  
但现实世界里，一条 HTTP 请求可能是 137 字节，一个代理数据包可能是 1 字节，也可能是 4096 字节。直接用 `EncryptBlock` 会立刻撞上两个难题：

1. **长度对不齐**：最后一块不够 8 字节怎么办？
2. **多块怎么衔接**：把消息切成 $P_1, P_2, P_3 \dots$ 之后，每一块是各算各的，还是前后联动？

解决这两个问题的机制，就叫 **分组工作模式（Block Cipher Modes of Operation）**。

### 文件地图 & 为什么要抽 `BlockCipher` 接口？

| 文件 | 角色 | 说明 |
| :--- | :--- | :--- |
| [`cipher.go`](cipher.go) | **已提供** | 定义了通用接口 `BlockCipher`，以及 `NewDESBlockCipher(key)`——把你 Step 1 手写的 `step01_des.EncryptBlock/DecryptBlock` 包装成面向 `[]byte` 的分组密码。 |
| [`modes.go`](modes.go) | **你的工作区** | 5 个函数存根：`PKCS7Pad/Unpad`、`Encrypt/DecryptECB`、`Encrypt/DecryptCBC`、`CryptCTR`。 |
| [`modes_test.go`](modes_test.go) | **分步验收测试** | 对应 2.1 ~ 2.5 的 5 个测试，会同时套在你手写的 DES（8B 块）和 Go 标准库 AES（16B 块）上验收！ |

> **为什么不直接把 `step01_des.EncryptBlock` 写死在工作模式里？**  
> 密码学工程有一条黄金抽象：**算法（DES / AES）与工作模式（ECB / CBC / CTR）完全正交解耦**。  
> 只要你的工作模式只依赖 `BlockCipher` 的 `BlockSize()`、`EncryptBlock()`、`DecryptBlock()`（而不是把块大小写死成 `8`），同一套代码明天换上 AES（16 字节块）也能一字不改直接运行——这也是 Go 标准库 `crypto/cipher.Block` 的真实设计！

---

## Step 2.1：解决“长度不对齐”——PKCS#7 填充

### 原理精讲

像 ECB 和 CBC 这样的模式要求输入长度**必须是 `blockSize` 的整数倍**。**PKCS#7** 是业界最标准的填充规则，规则只有一句话：

> **计算还差多少字节凑齐一整块：`padLen = blockSize - (len(data) % blockSize)`，然后在末尾追加 `padLen` 个字节，每个字节的值都等于 `byte(padLen)`。**

拿 `blockSize = 8` 追踪三个具体例子：
- `"hello"`（5 字节）：`padLen = 8 - 5 = 3` → 末尾补 3 个 `0x03` → `['h','e','l','l','o', 0x03, 0x03, 0x03]`
- `""`（0 字节）：`padLen = 8 - 0 = 8` → 补一整块 8 个 `0x08`
- `"12345678"`（刚好 8 字节）：`padLen = 8 - 0 = 8` → **必须额外补一整块 8 个 `0x08`！**

> **为什么刚好满 8 字节还要白白多补一整块？**  
> 设想一下如果不补：假设原始明文恰好是 `['a','b','c','d','e','f','g', 0x01]`（最后 1 个字节刚好是数值 `1`）。  
> 解密方收到后执行去填充时，怎么知道末尾这个 `0x01` 是“7 字节明文 + 1 字节填充”，还是“8 字节原样明文”？**根本分不清！**  
> 强制规定「永远至少补 1 字节、满块就补整块」，解密方就**永远可以无歧义地**看最后一个字节的值 `padLen`，然后剥掉末尾 `padLen` 个字节。

**去填充 `PKCS7Unpad` 必须严格校验以下 4 条，任何一条不满足都返回 `ErrInvalidPadding`：**
1. `len(data) == 0` 或 `len(data) % blockSize != 0`
2. 取出末尾字节 `padLen := int(data[len(data)-1])`，它必须在 `[1, blockSize]` 之间（注意 `0` 是非法的！）
3. 末尾连续 `padLen` 个字节的值，**每一个**都必须等于 `byte(padLen)`（不能只看最后一个字节！）

### 动手写代码

在 [`modes.go`](modes.go) 中实现 `PKCS7Pad` 和 `PKCS7Unpad`（注意 `PKCS7Pad` 不要原地修改调用方的原始 `data` 切片）。

完成后运行验收测试：

```bash
go test -v ./crypto/step02_modes -run TestPKCS7
```

---

## Step 2.2：最朴素的做法——ECB 模式（以及它的致命翻车）

### 原理精讲

**ECB（Electronic Codebook，电子密码本）** 是最直觉的做法：先用 `PKCS7Pad` 补齐，然后把明文每 `blockSize` 字节切一块，各自独立调用 `c.EncryptBlock` 拼在一起；解密时逐块 `c.DecryptBlock`，最后 `PKCS7Unpad`。

```text
明文:  [  P1  ]   [  P2  ]   [  P3  ]
          │          │          │
          ▼          ▼          ▼
      Encrypt(K) Encrypt(K) Encrypt(K)
          │          │          │
          ▼          ▼          ▼
密文:  [  C1  ]   [  C2  ]   [  C3  ]
```

听起来很合理？但它有一个致命缺陷：**相同的明文块，永远产出完全相同的密文块！**  
如果你的明文里有重复结构（比如图片的大片纯色背景、HTTP 协议的重复头、数据库里的重复字段），哪怕单块 DES 再强，**整体轮廓依然会被攻击者一眼看穿**——这就是密码学史上著名的「ECB 企鹅图」惨案。

### 动手写代码

在 [`modes.go`](modes.go) 中实现 `EncryptECB` 和 `DecryptECB`。

完成后运行验收测试，**仔细看终端里打印出来的 7×7 密文块图案**：

```bash
go test -v ./crypto/step02_modes -run TestECB
```

你会亲眼看到：虽然每个像素都被你写的 16 轮 DES 彻底加密成了乱码，但把密文块按相同密文画出来，**密文里赫然印着一个清清楚楚的大写字母 `H`！**

---

## Step 2.3：链式破局——CBC 模式与 IV

### 原理精讲

怎么让两块一模一样的明文（比如连续两个全黑像素）加密出截然不同的密文？  
**CBC（Cipher Block Chaining，密码分组链接）** 给出了一个极其巧妙的办法：

1. 引入一个长度为 `blockSize` 的随机起始块，叫做 **IV（Initialization Vector，初始化向量）**。
2. 每一块明文在送进 `EncryptBlock` 之前，先和**上一块的密文**做一次 XOR（第 1 块和 IV 做 XOR）：

```text
加密:
   IV ──► XOR(P1) ──► Encrypt(K) ──► C1 ──┐
                                          │
          ┌───────────────────────────────┘
          ▼
         XOR(P2) ──► Encrypt(K) ──► C2 ──► ...

解密:
   C1 ──► Decrypt(K) ──► XOR(IV) ──► P1
   C2 ──► Decrypt(K) ──► XOR(C1) ──► P2
```

公式极其简洁：
- 加密：$C_i = E_K(P_i \oplus C_{i-1})$，其中 $C_0 = \text{IV}$
- 解密：$P_i = D_K(C_i) \oplus C_{i-1}$，其中 $C_0 = \text{IV}$

> **IV 需要像密钥一样严格保密吗？**  
> **不需要！** 真实协议（如 TLS、虚拟网络隧道）通常直接把随机生成的 IV 明文拼在密文最前面发给对方。IV 的作用不是保密，而是保证**「同一把密钥加密同一条明文两次，也会产出两段完全不同的密文」**，因此 IV 必须随机、不可预测、绝不复用。

**CBC 依然留下的工程痛点：**
1. **加密无法并行**：算 $C_2$ 必须苦等 $C_1$ 算完（流水线串行依赖）。
2. **依然依赖填充**：而在真实网络协议里，如果服务端泄露了“填充是否合法”（`ErrInvalidPadding`），攻击者就能发动著名的 **Padding Oracle 攻击**，不用密钥逐字节解出全部明文！

### 动手写代码

在 [`modes.go`](modes.go) 中实现 `EncryptCBC` 和 `DecryptCBC`（别忘了校验 `len(iv) == c.BlockSize()`，且不要把块大小写死成 `8`——测试会同时用 8B 的 DES 和 16B 的 AES 来测你！）。

完成后运行验收测试：

```bash
go test -v ./crypto/step02_modes -run TestCBC
```

对比一下终端里打印出的 7×7 点阵图：刚才在 ECB 下清晰可见的字母 `H`，在 CBC 下 49 个像素块变成了 49 个互不相同的密文块，轮廓彻底灰飞烟灭！

---

## Step 2.4：把分组密码变成流密码——CTR 模式

### 原理精讲

能不能同时干掉 CBC 的两个痛点（**零填充** + **全并行**），甚至连 `DecryptBlock` 都不用写？  
答案就是现代密码学（包括 **Lab 3 的 AES-GCM**）的绝对主力：**CTR（Counter，计数器模式）**！

CTR 的思维逆转非常惊艳：**不再直接加密明文！而是拿分组密码去加密一个不断 `+1` 的计数器，生成一串源源不断的伪随机「密钥流（Keystream）」，然后和明文按字节异或：**

```text
  Counter_0 (IV)      Counter_1 (IV+1)     Counter_2 (IV+2)
        │                    │                    │
        ▼                    ▼                    ▼
    Encrypt(K)           Encrypt(K)           Encrypt(K)
        │                    │                    │
   Keystream_0          Keystream_1          Keystream_2
        │                    │                    │
       XOR(P1)              XOR(P2)              XOR(P3)
        │                    │                    │
        ▼                    ▼                    ▼
        C1                   C2                   C3
```

看看 CTR 一下子带来了多少神级优点：
1. **零填充（任意长度）**：明文只有 3 字节？把 8 字节 `Keystream_0` 截前 3 字节和明文 XOR 就完事，密文严格等于 3 字节！彻底告别 Padding Oracle。
2. **加解密完全同一个函数**：再异或一遍同样的密钥流就还原了明文，底层**只调用 `EncryptBlock`，永远用不到 `DecryptBlock`**！
3. **完全可并行 & 随机访问**：第 100 块只需要算 `EncryptBlock(IV + 100)`，多核 CPU / 硬件 AES-NI 可以火力全开。

**计数器递增约定（与 Go 标准库 `crypto/cipher.NewCTR` 100% 对齐）：**
- 复制一份 `counter := append([]byte(nil), iv...)`（**绝不能修改调用方的 `iv`！**）。
- 每生成一块 `keystream`（调用 `c.EncryptBlock(keystream, counter)`）后，把 `counter` 当作一个**大端无符号整数加 1**：
  从最后一个字节 `i = len(counter) - 1` 往前循环，`counter[i]++`，如果它没有溢出回 `0`（即 `counter[i] != 0`）就 `break`；否则继续向左进位！

### 动手写代码

在 [`modes.go`](modes.go) 中实现 `CryptCTR(c BlockCipher, iv, input []byte) ([]byte, error)`。

完成后运行验收测试（会直接和 Go 标准库 `crypto/cipher.NewCTR` 在 DES 与 AES 上逐字节对拍，包括跨字节进位边界）：

```bash
go test -v ./crypto/step02_modes -run TestCTR
```

---

## Step 2.5：CTR 模式下最致命的坑——Nonce/IV 复用（实验观察）

CTR 几乎完美，但它有一条**绝对不能碰的红线**：**同一把 Key 下，绝不能复用相同的 IV（Nonce）！**

不用写新代码，直接运行最后一个测试，亲眼看看违反红线的后果：

```bash
go test -v ./crypto/step02_modes -run TestCTRNonceReuse
```

**发生了什么？**  
如果两条消息 $M_1, M_2$ 用了同一个 `(Key, IV)`，它们就会异或上**完全相同的密钥流 $S$**：
- $C_1 = M_1 \oplus S$
- $C_2 = M_2 \oplus S$

攻击者不需要知道密钥，只要把截获的两段密文异或一下：
$$C_1 \oplus C_2 = (M_1 \oplus S) \oplus (M_2 \oplus S) = M_1 \oplus M_2$$
密钥流 $S$ 彻底蒸发了！如果攻击者猜到了其中一条明文（例如固定格式的 HTTP 协议头 `GET /public HTTP/1.1`），直接算 `C1 ^ C2 ^ M1`，你的机密明文 $M_2$ 瞬间裸奔！

> 这正是你在 **Lab 3（AES-GCM 加密隧道）** 中，每一个加密帧都必须严格递增 Nonce、绝不复用的根本原因！

---

## 通关检验 & 留给 Step 3 的思考

跑一次全量测试，确认 Step 2 全部绿灯：

```bash
go test -v ./crypto/step02_modes/...
```

到这里，你已经有了完整的 **DES-CTR** 加密能力。但为什么今天的互联网（HTTPS、WireGuard、网关引擎）没人用 DES-CTR，而是清一色用 **AES**？
下一节 **Step 3（从 DES 跃迁到 AES）**，我们来看看 DES 为什么扛不住现代算力，以及 AES 的 SPN 架构到底强在哪里！

---

## 名词速查表（Glossary）

| 术语 | 一句话大白话 |
| :--- | :--- |
| **工作模式（Mode of Operation）** | 把固定块大小的分组密码（如 8B DES / 16B AES）扩展成可加密任意长度数据的套壳方案。 |
| **PKCS#7 填充** | 差 $n$ 字节就补 $n$ 个值为 $n$ 的字节；满块也必须额外补一整块，以保证去填充无歧义。 |
| **ECB（电子密码本）** | 每块独立加密；相同明文块产出相同密文块，会严重泄露数据轮廓，实战中**禁止使用**。 |
| **CBC（密码分组链接）** | 每块明文先和上一块密文（首块与 IV）异或再加密；消除轮廓泄露，但加密串行且依赖填充。 |
| **IV / Nonce** | 初始化向量 / 一次性随机数；不需保密，但必须保证同一密钥下不复用（CBC 需不可预测，CTR 只需唯一）。 |
| **CTR（计数器模式）** | 用分组密码加密递增计数器生成密钥流，再与明文异或；零填充、可并行、加解密同一套代码，但严禁复用 Nonce。 |
