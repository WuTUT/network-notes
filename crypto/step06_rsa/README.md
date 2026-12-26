# Step 6：公钥加密与数字签名 —— RSA 与“教科书 RSA”陷阱

> 上一步你在 Step 5.4 亲手用 MITM 攻破了纯 DH——根因是“**无法验证对方公钥的身份**”。  
> 这一步，你将用极简数论直觉亲手实现 **RSA 非对称加解密与数字签名**，再亲手复现**教科书 RSA 的密文延展性攻击**（不知密钥也能把加密金额直接翻倍！），最后对接 Go 标准库现代安全方案 **`RSA-PSS`**。

---

## 0. 痛点先行：如何证明“这条消息 / 这个公钥真的是你发的”？

对称加密（AES）和 MAC（HMAC）都是**双刃剑**：加密方和验证方拿的是**同一把钥匙**。这意味着：
- 如果把 HMAC 密钥发给全世界来验证你的消息，那全世界也能伪造你的消息；
- 你需要一把**非对称钥匙**：**私钥（Private Key）**只有你自己攥着，**公钥（Public Key）**可以贴在公告栏上人人可见：
  - **加密场景**：任何人用你的公钥加密，只有你的私钥能解开；
  - **签名场景（TLS 1.3 的核心用法！）**：只有你的私钥能盖章（签名），任何人都能用你的公钥验证印章真伪！

### 文件地图

| 文件 | 角色 | 说明 |
| :--- | :--- | :--- |
| [`rsa.go`](rsa.go) | **你的工作区** | 已提供 `RSAPublicKey`、`RSAPrivateKey`、`RSAKeyPair`；待你实现 `ModInverse`、`GenerateKeyPair`、`EncryptTextbook`/`DecryptTextbook`、`SignHash`/`VerifyHash`、`ForgeMultiplicativeCiphertext` 以及标准库 `SignPSS`/`VerifyPSS`。 |
| [`rsa_test.go`](rsa_test.go) | **分步验收测试** | 逐关验收 6.1 ~ 6.4（含经典小素数手算对拍、1024-bit 实测、无密钥金额翻倍攻击与 RSA-PSS 验收）。 |

---

## 1. 一组小数字看懂 RSA 的全部核心（最少够用数论）

> **大白话直觉（大数分解陷阱门）**：  
> 给你两个 1024-bit 大素数 $p$ 和 $q$，把它们乘起来 $n = p \cdot q$ 只要微秒级；但只给你乘积 $n$，让你反推 $p$ 和 $q$（**大整数质因数分解问题**）连超级计算机都算不完。  
> 而知道 $p, q$ 就相当于握住了“陷阱门”：你能算出 $\varphi(n) = (p-1)(q-1)$，进而一键求出能把加密完美还原的私钥指数 $d$！

用经典小素数跑通全链路：$p = 61, q = 53$：
1. **算模数 $n$**：$n = 61 \times 53 = 3233$
2. **算欧拉函数 $\varphi(n)$**：$\varphi(n) = (61 - 1)(53 - 1) = 60 \times 52 = 3120$
3. **选公钥指数 $e$**（与 $\varphi(n)$ 互质，工业界几乎固定选 `65537`）：这里选 $e = 17$
4. **求私钥指数 $d$**（满足 $e \cdot d \equiv 1 \pmod{\varphi(n)}$，即 $e$ 模 $\varphi(n)$ 的**模反元素**）：
   $$17 \times 2753 = 46801 = 15 \times 3120 + 1 \implies d = 2753$$
5. **加解密演示（明文 $m = 65$）**：
   - 加密：$c = m^e \bmod n = 65^{17} \bmod 3233 = 2790$
   - 解密：$m' = c^d \bmod n = 2790^{2753} \bmod 3233 = 65$（根据欧拉定理，$m^{ed} \equiv m^{1 + k\varphi(n)} \equiv m \pmod n$！）

---

## Step 6.1：手写扩展欧几里得求模反元素 `ModInverse`

### 原理精讲

给定整数 $e$ 和模数 $m$（如 $\varphi(n)$），求 $d \in [0, m-1]$ 使得 $e \cdot d \equiv 1 \pmod m$，等价于解方程 $e \cdot x + m \cdot y = \gcd(e, m) = 1$。

**扩展欧几里得算法（迭代版，约 15 行代码，无递归爆栈风险）**：
- 维护两组状态：余数 `(oldR, r) = (e, m)`，以及对应的系数 `(oldS, s) = (1, 0)`；
- 只要 `r != 0`：
  - 算商 `q = oldR / r`；
  - `(oldR, r) = (r, oldR - q*r)`；
  - `(oldS, s) = (s, oldS - q*s)`；
- 循环结束时，`oldR` 就是 $\gcd(e, m)$：
  - 如果 `oldR != 1`，说明 $e$ 和 $m$ 不互质，**不存在模反元素**，返回 `ErrNoModInverse`；
  - 否则 `oldS` 可能为负数，做一次规范化 `((oldS % m) + m) % m` 即可得到正整数 $d$！

> **为什么一定要亲手写一次 `ModInverse`？**  
> 它不只是 RSA 的核心，下一章 **Step 7（椭圆曲线）** 里每一次“点加”计算斜率时，有限域里的除法全靠模反元素！

### 动手写代码

在 [`rsa.go`](rsa.go) 中实现 `ModInverse(e, m *big.Int) (*big.Int, error)`（不要调用 `big.Int.ModInverse`），运行测试与标准库对拍：

```bash
go test -v ./crypto/step06_rsa -run TestModInverse
```

---

## Step 6.2：实现教科书 RSA 密钥生成与加解密

### 原理精讲

- `GenerateKeyPair(p, q, e *big.Int) (*RSAKeyPair, error)`：
  1. 计算 $n = p \cdot q$ 与 $\varphi(n) = (p-1)(q-1)$；
  2. 调用你刚写的 `ModInverse(e, phi)` 算出私钥 $d$；
  3. 组装公钥 `(N, E)` 与私钥 `(N, D)` 返回。
- `EncryptTextbook(pub *RSAPublicKey, m *big.Int)`：校验 $0 \le m < N$ 后，计算 $m^E \bmod N$（可直接用 `big.Int.Exp` 或你 Step 5 的 `step05_dh.ModExp`）。
- `DecryptTextbook(priv *RSAPrivateKey, c *big.Int)`：校验 $0 \le c < N$ 后，计算 $c^D \bmod N$。

### 动手写代码

在 [`rsa.go`](rsa.go) 中实现上述 3 个函数，运行测试：

```bash
go test -v ./crypto/step06_rsa -run TestTextbookRSA
```

---

## Step 6.3：数字签名与“教科书 RSA”的致命延展性攻击

### 原理精讲

1. **为什么签名必须“先 Hash 再签”？**
   - 一是因为 RSA 只能处理小于 $N$ 的数字，长文档放不下；
   - 二是 SHA-256 把任意消息压缩成固定 32 字节（256-bit），只要改 1 个 bit，哈希值就彻底雪崩：
     - `SignHash(priv, msg)`：算 `h := sha256.Sum256(msg)`，转为大整数 $H$，用私钥计算 $\text{sig} = H^D \bmod N$；
     - `VerifyHash(pub, msg, sig)`：用公钥算 $H' = \text{sig}^E \bmod N$，对比 $H'$ 是否等于 `SHA256(msg)`！

2. **亲手攻破“教科书 RSA”：乘法延展性攻击（Multiplicative Malleability）**  
   教科书 RSA 直接算 $c = m^e \bmod n$，没有任何随机填充（Padding），它具有一个可怕的代数性质——**乘法同态**：
   $$c' = c \cdot (\text{factor}^e \bmod n) \bmod n = m^e \cdot \text{factor}^e \bmod n = (m \cdot \text{factor})^e \bmod n$$
   攻击者截获加密后的转账金额密文 $c$（**既不知道原金额 $m$，也不知道私钥 $d$**），只要乘上 `2^e mod n`，服务端用私钥正常解密后，金额就会神不知鬼不觉地变成 **`2 * m`**！

   > **工业界如何根治？**  
   > 给明文/哈希加上带随机盐的**填充方案（Padding）**：加密用 **OAEP**，签名用 **PSS**。一旦加入随机填充，同样的明文每次加密结果完全不同，乘法代数结构也被彻底摧毁！

### 动手写代码

在 [`rsa.go`](rsa.go) 中实现 `SignHash`、`VerifyHash` 与 `ForgeMultiplicativeCiphertext`，运行验收：

```bash
go test -v ./crypto/step06_rsa -run TestTextbookRSASignAndMalleability
```

---

## Step 6.4：对接工业标准 —— Go 标准库 `RSA-PSS`

### 原理精讲

现实工程中**绝对不要用教科书 RSA**。在 Go 里做现代 RSA 签名，应当使用标准库 `crypto/rsa` 的 **`rsa.SignPSS` / `rsa.VerifyPSS`**（配合 `crypto.SHA256`）：
- 每次调用 `SignPSS` 都会混入 `crypto/rand.Reader` 的随机盐，哪怕对**完全相同的消息**签两次，生成的签名也截然不同；
- 但两条签名都能通过 `VerifyPSS` 的验证！

### 动手写代码

在 [`rsa.go`](rsa.go) 中实现 `SignPSS` 与 `VerifyPSS`，运行验收：

```bash
go test -v ./crypto/step06_rsa -run TestStdlibRSAPSS
```

### 留给 Step 7 的两个痛点

1. **太重太慢**：为了抵御现代质因数分解算法，RSA 密钥至少要 **2048~3072 bit**，生成和签名开销极大；
2. **RSA 密钥交换没有前向保密（PFS）**：早期 TLS 1.2 允许客户端用服务器 RSA 公钥直接加密一个随机预主密钥发过去——一旦服务器私钥几年后泄露，黑客拿它解开当年录下的所有抓包流量，历史通信全盘沦陷！

所以 **TLS 1.3 彻底禁止了 RSA 密钥交换**，改用更短、更快、每次连接都换新临时密钥的 **ECDHE（椭圆曲线 Diffie-Hellman）**！下一站：[**Step 7：椭圆曲线、X25519 与签名陷阱**](../step07_ecc/README.md)！
