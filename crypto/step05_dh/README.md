# Step 5：密钥交换的魔法 —— Diffie-Hellman (DH)、HKDF 与中间人攻击

> 本节是密码学第二季（非对称加密篇）的开篇：  
> 你将先用几十行 Go 亲手实现 **快速模幂 + Diffie-Hellman 密钥交换**，再复用你 Step 4 手写的 `HMACSHA256` 拼出工业级 **HKDF**（RFC 5869）来派生 AES-GCM 密钥，最后亲手扮演中间人（Eve）把纯 DH 频道彻底攻破，为 Step 6 的数字签名埋下伏笔！

---

## 0. 痛点先行：AES-GCM 已经够强了，怎么在公网上把密钥交到对方手里？

在第一季（Step 1~4）和 **Lab 3a（AEAD 分帧隧道）** 中，我们已经有了近乎完美的对称认证加密 `AES-GCM`。但它有一个致命前提：**通信双方必须事先拥有同一把密钥（PSK）**。

现实互联网里立刻会撞上两堵墙：
1. **密钥分发难题（Key Distribution Problem）**：你第一次用浏览器访问 `https://github.com`，你和 GitHub 素未谋面，中间全是运营商和公共 Wi-Fi，你总不能先明文发一把 AES 密钥过去吧？
2. **前向保密缺失（No Forward Secrecy）**：如果长期共用一把静态 PSK（如 AEAD 分帧隧道 配置文件里的密码），攻击者今天把你加密流量全录下来存硬盘，哪怕三年后你的配置文件泄露，过去三年的历史密文会一瞬间全部裸奔。

**Diffie-Hellman（1976 年）** 是人类密码学史上最伟大的“魔术”之一：它让两个素未谋面的人，**哪怕所有聊天记录都被窃听者完整录屏，依然能隔空算出一把只有他俩知道的共享密钥**！

### 文件地图

| 文件 | 角色 | 说明 |
| :--- | :--- | :--- |
| [`dh.go`](dh.go) | **你的工作区** | 已提供 `DHParams`、`DHKeyPair`、`RFC3526Group14()`（标准 2048-bit 素数）；待你实现 `ModExp`、`GenerateKeyPair`、`ComputeSharedSecret`、`HKDFExtract`/`HKDFExpand` 与 `MITMAttack`。 |
| [`dh_test.go`](dh_test.go) | **分步验收测试** | 逐关验收 5.1 ~ 5.4（含 RFC 5869 官方测试向量与完整 MITM 篡改实战）。 |

---

## 1. 一条小数字实例看懂 DH 的核心魔法

> **大白话直觉（颜料混合类比）**：  
> 混合两种颜料很容易（正向计算），但给你一桶混好的棕色颜料，让你拆出原本的配方几乎不可能（逆向求解）。  
> 在数学里，这个“容易混合、极难拆分”的单向函数就是 **模幂运算（Modular Exponentiation）**：已知 $g, p, a$ 算 $g^a \bmod p$ 只要毫秒级；但只知道 $g, p, g^a \bmod p$ 反推私钥 $a$（**离散对数问题，DLP**）在 2048-bit 大素数下连全地球算力都算不出来。

用一组真实小数字跑一遍全链路：公开约定素数 $p = 23$，生成元 $g = 5$（全网可见，窃听者 Eve 也知道）：

```text
  Alice (选私密数字 a = 6)                        Bob (选私密数字 b = 15)
  ────────────────────────                       ────────────────────────
  1. 算公开值 A = 5^6 mod 23 = 8                 1. 算公开值 B = 5^15 mod 23 = 19
                 │                                              │
                 └─────── 公网明文发送 A = 8 ───────────────────►│
                 │◄────── 公网明文发送 B = 19 ──────────────────┘
                 │                                              │
  2. 算共享秘密 S = B^a mod 23                   2. 算共享秘密 S = A^b mod 23
                 = 19^6 mod 23 = 2                              = 8^15 mod 23 = 2
```

为什么两边一定会算出完全一样的 `2`？因为初中指数律：
$$S_{\text{Alice}} = (g^b)^a \bmod p = g^{ab} \bmod p = (g^a)^b \bmod p = S_{\text{Bob}}$$

窃听者 Eve 只看到了 $p=23, g=5, A=8, B=19$。她既不知道 $a$ 也不知道 $b$，只要 $p$ 是 2048-bit 的大素数，她永远算不出 $g^{ab} \bmod p$！

---

## Step 5.1：手写快速模幂 `ModExp`

### 原理精讲

如果真按定义把 $g$ 连乘 $a$ 次（当 $a$ 是一个 2048-bit 随机数，大小约 $2^{2048}$），宇宙毁灭也乘不完。  
工程上用的是 **平方-乘算法（Square-and-Multiply / Binary Exponentiation）**，把指数 $e$ 按二进制位展开：

例如算 $5^{13} \bmod 23$，因为 $13 = (1101)_2 = 8 + 4 + 1$：
- 初始化 `result = 1`，`b = base mod mod`（注意先做副本，别原地改坏调用方的 `*big.Int`！）；
- 从低位到高位扫描 `exp` 的每一个 bit（`exp.Bit(i)` 或右移拷贝）：
  - 如果当前最低位是 `1`：`result = (result * b) % mod`；
  - 每一步都把底数平方：`b = (b * b) % mod`。
- 边界情况：若 `mod == 1`，任何数模 1 都是 `0`；若 `exp == 0`（且 `mod > 1`），结果为 `1`。

2048-bit 指数只需要最多 **2048 次**循环，毫秒级完成！

### 动手写代码

在 [`dh.go`](dh.go) 中实现 `ModExp(base, exp, mod *big.Int) *big.Int`（**禁止直接调用 `big.Int.Exp`**，亲手写平方-乘循环）。

运行测试，与 Go 标准库 `big.Int.Exp` 在小数字和 2048-bit 大素数上对拍：

```bash
go test -v ./crypto/step05_dh -run TestModExp
```

---

## Step 5.2：实现经典 Diffie-Hellman 密钥交换

### 原理精讲

[`dh.go`](dh.go) 里已经预先准备了两个结构体和一组工业标准参数 `RFC3526Group14()`（2048-bit 安全素数 `P` 与生成元 `G = 2`）：
- `GenerateKeyPair(params *DHParams) (*DHKeyPair, error)`：
  1. 用 `crypto/rand.Int` 生成随机私钥 `priv`（范围为 $[2, P-2]$，避免退化成 0、1 或 $P-1$）；
  2. 用你刚写的 `ModExp(params.G, priv, params.P)` 算出公钥 `pub`。
- `ComputeSharedSecret(params *DHParams, myPriv, peerPub *big.Int) (*big.Int, error)`：
  1. **工程安全检查**：必须校验对方的公钥 `peerPub` 满足 $2 \le \text{peerPub} \le P-2$（防止恶意对方发来 `0`、`1` 或 `P-1` 实施**小子群攻击**，把共享秘密强行钉死在 `1`！）；
  2. 返回 `ModExp(peerPub, myPriv, params.P)`。

### 动手写代码

在 [`dh.go`](dh.go) 中实现 `GenerateKeyPair` 与 `ComputeSharedSecret`。运行验收：

```bash
go test -v ./crypto/step05_dh -run TestDHKeyExchange
```

---

## Step 5.3：为什么共享秘密不能直接当 AES 密钥？—— 手写 HKDF（RFC 5869）

### 原理精讲

DH 算出来的 `sharedSecret` 是一个 2048-bit（256 字节）的大整数。**千万不要直接截前 16 字节当 AES-128 密钥！**原因有二：
1. **熵分布不均匀**：大整数模素数后的字节流不是均匀随机的（某些高位 bit 概率偏置）；
2. **一秘多用需求**：真实协议（如 TLS 1.3 / WireGuard）往往需要从同一个共享秘密派生出**多把独立密钥**（客户端写密钥、服务端写密钥、IV 等）。

现代密码学统一使用 **HKDF（HMAC-based Key Derivation Function，RFC 5869）**，它极其简洁，直接复用你 **Step 4 手写的 `step04_aead.HMACSHA256`**！分两步：

1. **`HKDFExtract(salt, ikm []byte) []byte`（提取：把高熵但不均匀的原材料 `ikm` 浓缩成 32 字节均匀伪随机密钥 `PRK`）**
   - 如果 `len(salt) == 0`，规范要求将其视为 `32` 个 `0x00` 字节；
   - 返回 `HMACSHA256(salt, ikm)`（注意：`salt` 是 HMAC 的 key，`ikm` 是消息！）。

2. **`HKDFExpand(prk, info []byte, length int) ([]byte, error)`（扩展：按上下文标签 `info` 派生任意长度 `length` 的输出密钥 `OKM`）**
   - 最大允许长度为 `255 * 32` 字节，超限或 `length < 0` 返回错误；
   - 按块迭代 `counter = 1, 2, ...`（单字节 `byte(counter)`）：
     - $T(0) = \text{空切片}$
     - $T(i) = \text{HMACSHA256}\bigl(\text{prk},\; T(i-1) \;\|\; \text{info} \;\|\; \text{byte}(i)\bigr)$
   - 拼接 $T(1) \| T(2) \| \dots$ 并截取前 `length` 字节返回！

> **为什么 `info` 很重要？**  
> 在 Step 8 的 Mini-TLS 1.3 里，你会看到同一个 `PRK` 配合不同的 `info`（如 `"client write key"` vs `"server write key"`），就能安全派生出完全无关的多把子密钥！

### 动手写代码

在 [`dh.go`](dh.go) 中实现 `HKDFExtract` 与 `HKDFExpand`，运行测试与 **RFC 5869 官方标准测试向量**逐字节对拍：

```bash
go test -v ./crypto/step05_dh -run TestHKDF
```

---

## Step 5.4：亲手攻破纯 DH —— 中间人攻击（MITM）

### 原理精讲

现在 Alice 和 Bob 用 `DH + HKDF + AES-GCM` 搭起了一条看起来无懈可击的加密频道。  
但是，**如果网络上有一个主动攻击者 Eve 劫持了他们的路由器呢？**

```text
Alice (a, A) ──────►  Eve (拦截 A，生成自己的 e, E)  ──────► Bob (b, B)
             ◄──────  Eve (拦截 B，把 E 发给 Alice)  ◄──────

结果：
- Alice 以为自己在和 Bob 协商，实际算出的密钥是 K_AE = HKDF(E^a mod p)
- Bob   以为自己在和 Alice 协商，实际算出的密钥是 K_BE = HKDF(E^b mod p)
- Eve   手里同时握着 K_AE 和 K_BE！
```

当 Alice 用 `K_AE` 加密 `"pay=10&to=bob"` 发出去：
1. Eve 用 `K_AE` 轻松解密看到明文；
2. Eve 把它篡改成 `"pay=9999&to=eve"`；
3. Eve 用 `K_BE` 重新做一次合法的 `AES-GCM` 加密发给 Bob；
4. **Bob 的 `AES-GCM` 认证标签校验 100% 通过！完全以为这是 Alice 发来的！**

### 动手写代码

在 [`dh.go`](dh.go) 中实现 `MITMAttack`（模拟 Eve 的完整劫持与篡改闭环），运行验收测试，亲眼见证纯 DH 在主动中间人面前的脆弱：

```bash
go test -v ./crypto/step05_dh -run TestDHMITM
```

### 留给 Step 6 的核心痛点

为什么 Eve 能得手？**因为 Bob 收到公钥时，没有任何办法证明这个公钥确实来自 Alice！**  
怎么给公钥和消息盖上一个“只有私钥持有者能签、所有人都能用公钥验”的防伪印章？这就是 [**Step 6：RSA 非对称加解密与数字签名**](../step06_rsa/README.md) 要解决的问题！
