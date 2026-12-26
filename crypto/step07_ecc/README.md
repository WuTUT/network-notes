# Step 7：现代密码学的基石 —— 椭圆曲线（玩具曲线直觉 + X25519 + ECDSA 陷阱）

> 这一节我们采用**最务实的工程路线**：  
> 1. 先在一条极小的玩具素数域曲线上亲手实现**点加、倍点、标量乘与 Toy-ECDH**，彻底打破对椭圆曲线的神秘感；  
> 2. 随即切到 Go 标准库工业级 **`crypto/ecdh.X25519()`**，体会为什么 TLS 1.3、WireGuard 和 SSH 全都在用它；  
> 3. 最后亲手复现密码学史上最著名的惨案之一——**ECDSA Nonce `k` 复用攻击**（仅凭两条公开签名，2 行代数公式直接算出完整 P-256 私钥！）。

---

## 0. 痛点先行：为什么现代 TLS 1.3 / WireGuard 全都倒向了椭圆曲线？

| 对比维度 | 经典 DH / RSA | 椭圆曲线 ECC（如 X25519 / P-256） |
| :--- | :--- | :--- |
| 达到 128-bit 安全强度所需密钥长度 | **3072 bit**（384 字节） | **256 bit**（仅 32 字节！） |
| 临时密钥生成速度（支持 PFS） | 很慢（毫秒~几十毫秒） | 极快（微秒级，每条 TCP/TLS 连接都能现造一对！） |
| 握手网络开销 | 巨大 | 极小（X25519 公钥只有 32 字节） |

**核心直觉**：Step 5 的 DH 是在「大整数乘法群」里算 $g^a \bmod p$；而椭圆曲线（ECC）只是把底层运算换成了「曲线上的点加法」——
- 经典 DH 的乘法 `g * g * ... * g`（做 $a$ 次） → 换成椭圆曲线的**点加** `G + G + ... + G`（做 $a$ 次，记作标量乘 $a \cdot G$）；
- 经典 DH 的难题“已知 $g, g^a$ 反推 $a$” → 换成椭圆曲线的难题“已知基点 $G$ 和终点 $a \cdot G$，反推跳了多少步 $a$（**ECDLP**）”。

### 椭圆曲线应用全景图（同一个底层 `k * G`，长出两大分支）

很多初学者容易把 `ECDH`、`X25519`、`ECDSA`、`Ed25519` 混为一谈。其实它们**底层全都是同一件事——单向标量乘 `私钥(数字) × 基点 G = 公钥(点)`**，只是上层盖了两种不同用途的房子：

```text
                椭圆曲线底层原语：标量乘 Q = k · G（正向快，逆向不可解）
                                       │
              ┌────────────────────────┴────────────────────────┐
              ▼                                                 ▼
     [分支 A：密钥交换]                                 [分支 B：数字签名]
   解决：公网协商对称密钥                              解决：防伪认证（证明是我发的）
   ├─ 玩具版：Toy-ECDH（Step 7.2）                    ├─ 经典版：ECDSA / P-256（Step 7.4、Step 8）
   └─ 工业版：X25519（Step 7.3、Step 8、WireGuard）    └─ 现代版：Ed25519（无随机 k，防 PS3 惨案）
```

> **记住分工**：
> - **ECDH / X25519** 只做**密钥交换**，不做签名；
> - **ECDSA / Ed25519** 只做**数字签名**，不做加密也不做密钥交换；
> - 在 **Step 8（TLS 1.3）** 里，两者联手合作：**X25519** 负责每次连接现造临时对称密钥，**ECDSA** 负责给握手消息盖防伪章！

### 文件地图

| 文件 | 角色 | 说明 |
| :--- | :--- | :--- |
| [`ecc.go`](ecc.go) | **你的工作区** | 已提供玩具曲线结构 `ToyCurve`、`Point` 与标准玩具参数 `DefaultToyCurve()`；待你实现 `IsOnCurve`、`Add`、`ScalarMul`、`ToyECDH`、`X25519KeyExchange` 与 `RecoverPrivateKeyFromReusedNonce`。 |
| [`ecc_test.go`](ecc_test.go) | **分步验收测试** | 逐关验收 7.1 ~ 7.4（含 $y^2 = x^3 + 2x + 2 \pmod{17}$ 完整手算验证、X25519 协商与真实 P-256 私钥秒解复现）。 |

---

## 1. 一条小曲线看懂椭圆曲线“点加”到底在算什么

在实数平面上，椭圆曲线方程是 $y^2 = x^3 + ax + b$。两点相加 $P + Q$ 的几何直觉非常优雅：**过 $P, Q$ 画一条直线，找到与曲线的第三个交点，再关于 $x$ 轴翻折一下**！  
搬到有限域 $\mathbb{F}_p$（所有运算都 $\bmod\; p$）上，几何图像变成了离散的点阵，但代数公式**一字不差**（只是把普通除法换成你 Step 6 刚写过的**模反元素**！）：

给定素数模 $p$ 与曲线 $y^2 \equiv x^3 + ax + b \pmod p$，设无穷远点 $\mathcal{O}$（用 `Point{Infinity: true}` 表示，相当于加法里的 `0`）：

1. **零元规则**：$\mathcal{O} + Q = Q$，$P + \mathcal{O} = P$。
2. **互为逆元**：如果 $x_1 = x_2$ 且 $(y_1 + y_2) \equiv 0 \pmod p$（两点上下对称，或者倍点时 $y_1 = 0$，切线垂直），则 $P + Q = \mathcal{O}$。
3. **斜率 $\lambda$**：
   - **两点不同（点加 $P \neq Q$）**：
     $$\lambda = (y_2 - y_1) \cdot (x_2 - x_1)^{-1} \bmod p$$
   - **两点相同（倍点 $P = Q$，求切线斜率）**：
     $$\lambda = (3 x_1^2 + a) \cdot (2 y_1)^{-1} \bmod p$$
4. **新坐标 $(x_3, y_3)$**：
   $$x_3 = (\lambda^2 - x_1 - x_2) \bmod p$$
   $$y_3 = (\lambda(x_1 - x_3) - y_1) \bmod p$$

> **用真实小数字手算一遍**：取 $y^2 \equiv x^3 + 2x + 2 \pmod{17}$，基点 $G = (5, 1)$：
> - 算 $2G = G + G$：$\lambda = (3 \cdot 5^2 + 2)(2 \cdot 1)^{-1} = 77 \cdot 9 \equiv 13 \pmod{17}$，得 $x_3 = 13^2 - 10 \equiv 6$，$y_3 = 13(5 - 6) - 1 \equiv 3 \implies 2G = (6, 3)$；
> - 算 $3G = 2G + G$：$\lambda = (1 - 3)(5 - 6)^{-1} = 2$，得 $x_3 = 4 - 11 \equiv 10$，$y_3 = 2(6 - 10) - 3 \equiv 6 \implies 3G = (10, 6)$；
> - 一路加到第 19 次时，$19G = \mathcal{O}$（说明基点 $G$ 的阶为 19，绕一圈回到原点！）。

---

## Step 7.1：手写玩具曲线的 `IsOnCurve`、`Add` 与 `ScalarMul`

### 原理精讲

- **`IsOnCurve(pt Point) bool`**：无穷远点视为在曲线上；否则检查 $y^2 \equiv x^3 + ax + b \pmod p$。
- **`Add(p1, p2 Point) Point`**：按上面 4 条公式实现（注意 Go 里 `big.Int.Mod` 总会返回非负余数，写起来非常省心；模反元素可以直接用你 Step 6 的 `ModInverse` 或 `new(big.Int).ModInverse`）。
- **`ScalarMul(k *big.Int, pt Point) Point`（倍点-相加算法，Double-and-Add）**：
  - 和你 Step 5 写的快速模幂 `ModExp` **结构一模一样**！只是把 `result = 1` 换成 `result = ∞`，把“乘”换成 `Add`，把“平方”换成 `Add(cur, cur)`！

### 动手写代码

在 [`ecc.go`](ecc.go) 中实现 `IsOnCurve`、`Add` 与 `ScalarMul`，运行验收测试：

```bash
go test -v ./crypto/step07_ecc -run TestToyCurvePointAdd
```

---

## Step 7.2：在玩具曲线上跑通 `ToyECDH`

### 原理精讲

有了 `ScalarMul`，ECDH 简直简单到令人发指：
- Alice 选私钥 $a$，算出公钥点 $A = a \cdot G$；
- Bob 选私钥 $b$，算出公钥点 $B = b \cdot G$；
- Alice 算共享点 $S = a \cdot B = a \cdot (b \cdot G)$；
- Bob 算共享点 $S = b \cdot A = b \cdot (a \cdot G)$！

在 [`ecc.go`](ecc.go) 中实现 `ToyECDH`，运行测试：

```bash
go test -v ./crypto/step07_ecc -run TestToyCurveECDH
```

---

## Step 7.3：工业级实战 —— Go 标准库 `X25519` + `HKDF`

### 原理精讲

在真实世界里，自己手写大素数域椭圆曲线极容易引入**时序侧信道漏洞**。Go 1.20+ 内置了极其优雅安全的 **`crypto/ecdh`** 包：
- 调用 `ecdh.X25519().GenerateKey(rand.Reader)` 生成一对 32 字节临时密钥；
- 用 `priv.ECDH(peerPub)` 一步算出 32 字节共享秘密；
- 再用你 Step 5 手写的 `step05_dh.HKDFExtract` + `HKDFExpand` 派生出 32 字节对称会话密钥！

> **为什么几乎所有现代代理协议都选 X25519？**  
> **TLS 1.3**、**WireGuard**、**SSH** 全部首选 X25519：公钥固定 32 字节、无需复杂的点在曲线上校验、天然常量时间抗侧信道攻击，且在纯 CPU 上每秒能做上万次密钥交换！

在 [`ecc.go`](ecc.go) 中实现 `X25519KeyExchange`，运行测试：

```bash
go test -v ./crypto/step07_ecc -run TestX25519KeyExchange
```

---

## Step 7.4：经典攻击复现 —— ECDSA Nonce `k` 复用秒解私钥（索尼 PS3 惨案）

### 原理精讲

#### 先理清椭圆曲线家族的分工（别把 ECDH 和 ECDSA 搞混！）

| 算法 | 本质 | 干什么用？ | 在本系列中出现的位置 |
| :--- | :--- | :--- | :--- |
| **ECDH / X25519** | 椭圆曲线 Diffie-Hellman | **密钥交换**（协商对称密钥） | Step 7.2、7.3，以及 Step 8 的临时密钥交换 |
| **ECDSA** | 椭圆曲线数字签名算法（如 P-256） | **数字签名**（私钥签名、公钥验签） | **Step 7.4（本节）**，以及 Step 8 的证书与 `CertificateVerify` |
| **Ed25519** | 现代确定性椭圆曲线签名 | **数字签名**（无随机 `k`，根治 Nonce 复用） | SSH、现代 TLS 1.3 |

> **为什么 ECDSA 签出的结果是“一对（两个）”数字 `(r, s)`，而不像 RSA 只有 1 个 `sig`？**  
> 在 RSA 里，公钥 `e` 和私钥 `d` 互逆，验签直接把 `sig^e mod n` 逆回来就行；但在椭圆曲线里，私钥是数字 `d`、公钥是曲线上的点 `Q = d*G`，没法直接“逆回来”。  
> 所以 ECDSA 改用**「临时承诺 + 私钥证明」**：
> 1. 签名时先摇一个一次性随机数 `k`，算出临时点 `R = k*G`，把它的横坐标 **`r`** 写进签名（给验签人当靶子）；
> 2. 用私钥 `d` 算出证明值 **`s`**，满足 `s * k ≡ z + r * d (mod n)`；
> 3. 验签人不知 `k` 也不知 `d`，但把等式两边同乘基点 `G` 得 `k*G = (z*s⁻¹)*G + (r*s⁻¹)*Q`，算出右边这个点，核对它的横坐标是否等于签名里的 `r`！
>
> 在真实 Go 工程中，使用 `crypto/ecdsa` 只需 3 行（Step 8 会直接用到）：
> ```go
> priv, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
> hash := sha256.Sum256(msg)
> sig, _ := ecdsa.SignASN1(rand.Reader, priv, hash[:]) // 自动打包 (r, s)
> ok := ecdsa.VerifyASN1(&priv.PublicKey, hash[:], sig)
> ```

#### 符号速查表（本节所有字母含义）

| 符号 | 归属 | 含义 |
| :--- | :--- | :--- |
| `n` | 公开已知 | 椭圆曲线的阶（所有运算的模数，例如玩具曲线里是 `19`，P-256 里是 256-bit 素数） |
| `z1`, `z2` | 公开已知 | 两条不同消息分别做 `SHA-256` 哈希后转成的大整数 |
| `r` | 公开已知 | 两条签名共用的第一个数（`k*G` 的 x 坐标 `mod n`；因为复用了同一个 `k`，所以两条签名的 `r` 完全相同！） |
| `s1`, `s2` | 公开已知 | 两条签名各自的第二个数 |
| `k` | **未知秘密** | 受害者复用的一次性随机数（Nonce） |
| `d` | **未知秘密** | 受害者的**长期私钥**（我们的终极目标！） |

*(注：下面公式里的 `x⁻¹` 不是小数除法，而是你 Step 6 写过的**模反元素** `ModInverse(x, n)`。)*

#### 索尼 PS3 惨案：复用同一个 `k` 如何让私钥秒泄？

2010 年，黑客组织 fail0verflow 彻底攻破了索尼 PlayStation 3 的签名体系，原因竟然简单到让人哭笑不得：**索尼工程师在用 ECDSA 签名时，把本该每次随机生成的临时数 `k` 写死成了同一个常数！**

把两条签名的等式两边同时乘上 `k`，瞬间变成一道**初中二元一次方程组**（未知数只有 `k` 和 `d`）：
```text
式 (1):   s1 * k  ≡  z1 + r * d   (mod n)
式 (2):   s2 * k  ≡  z2 + r * d   (mod n)
```

**只需两步初中代数消元**：
1. **`式 (1) - 式 (2)`**，消掉 `r * d`，直接解出随机数 $k$：
   $$(s_1 - s_2) \cdot k \equiv (z_1 - z_2) \pmod n \implies k \equiv (z_1 - z_2) \cdot (s_1 - s_2)^{-1} \pmod n$$
2. **把 $k$ 代回 `式 (1)`**，直接解出长期私钥 $d$：
   $$r \cdot d \equiv (s_1 k - z_1) \pmod n \implies d \equiv (s_1 k - z_1) \cdot r^{-1} \pmod n$$

*(注意：Go 里减法可能得到负数，传给 `ModInverse` 前务必先 `.Mod(..., n)` 归正！还记得 Step 4 里 AES-GCM 的 Nonce 复用灾难吗？在密码学里，**Nonce 绝不能复用**是刻在骨子里的铁律！现代实现常用 RFC 6979 确定性 ECDSA 或 Ed25519 来彻底消除随机数生成器出 bug 的风险。)*

### 动手写代码

在 [`ecc.go`](ecc.go) 中实现 `RecoverPrivateKeyFromReusedNonce(n, z1, z2, r, s1, s2 *big.Int) (*big.Int, error)`，运行测试，亲手从真实 **P-256** 曲线的两条签名中扒出完整私钥并伪造新签名：

```bash
go test -v ./crypto/step07_ecc -run TestECDSANonceReuseAttack
```

### 万事俱备，只差临门一脚！

现在你手里已经攒齐了现代 TLS 1.3 的**全部密码学原语**：
- **ECDHE（X25519）** → 临时密钥交换与前向保密（PFS）
- **SHA-256 + HMAC → HKDF** → 握手摘要与会话密钥派生
- **数字签名（ECDSA / RSA-PSS）** → 防中间人掉包公钥
- **AES-GCM（AEAD）** → 机密性 + 完整性保护

只差最后一个拼图——**怎么相信服务器给的公钥属于 `example.com` 而不是黑客自签的？**  
进入第二季大结局：[**Step 8：X.509 信任链与 Mini-TLS 1.3 握手大合龙**](../step08_minitls/README.md)！
