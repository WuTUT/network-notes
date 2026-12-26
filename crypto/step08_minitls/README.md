# Step 8：信任链与大合龙 —— X.509 证书与 Mini-TLS 1.3 握手实战

> **密码学第二季终极收官！**  
> 到这里，你已经亲手造出了现代加密互联网的**全部零件**。写代码之前，我们先花 3 分钟把前面 7 步的零件重新认一遍、用一次真实的「浏览器访问 `https://bank.example.com`」跑通 **TLS 1.3 1-RTT 握手全链路**，并逐一拆解：**每一步到底在防哪种黑客攻击？如果删掉这一步会发生什么？**

---

## 0. 第一性原理：从“透明信封 + 坏邮递员”一步步反推出整个 TLS 1.3

与其死记硬背一堆密码学名词，不如把互联网想象成一张**到处都是透明信封、且邮递员（运营商 / 公共 Wi-Fi / 黑客）随时可能偷看、涂改甚至掉包信件的邮政系统**。

假设你的浏览器（Client）第一次给素未谋面的银行（Server：`bank.example.com`）发一条转账请求。**我们从零开始，看坏邮递员怎么一步步破坏你，而你又是怎么被逼着一步步引入每一个 TLS 模块的：**

### 第 1 轮：坏邮递员直接偷看明文
- **现状**：直接发 `GET /transfer?to=alice&amount=100`（裸奔 HTTP）。
- **破坏方式**：信封是透明的，邮递员顺手抄走你的登录 Cookie 和密码。
- **被逼引入 → 对称加密（AES，Step 3）**：把信锁进带密码锁的铁箱，速度快、邮递员看不懂。

### 第 2 轮：坏邮递员看不懂，但把密文精准改坏
- **现状**：只用纯加密（如 AES-CTR）。
- **破坏方式**：还记得 **Step 4.1 的比特翻转攻击**吗？邮递员虽然打不开箱子，但知道第 4~8 字节是金额，直接隔空篡改密文，把 `100` 改成 `9999`，银行解密时**毫无察觉**！
- **被逼引入 → 认证加密 AEAD（AES-128-GCM，Step 4）**：锁箱子的同时焊死一枚防伪封条（Auth Tag），密文只要被改 1 bit，银行验封条当场拒收。

### 第 3 轮：坏邮递员把合法的加密信复印 10 份反复投递（重放 & 乱序）
- **现状**：每封信都用 AES-GCM 锁好了。
- **破坏方式**：邮递员虽然改不动信的内容，但他把你那封合法的“确认转账 100 元”加密信**原封不动复印 10 份**寄给银行（重放攻击），或者把你连续发的第 1 封、第 2 封信调换顺序！而且如果双方共用同一把密钥和 Nonce，还会立刻触发 **AES-GCM Nonce 复用灾难**（明文直接泄露）。
- **被逼引入 → 双向独立密钥 + 递增序号 Nonce（`RecordNonce = baseIV ^ seq`，Step 8.3 & 8.4）**：
  - 客户端写、服务端写各用各的密钥与基础 IV（互不撞车）；
  - 每发一封信都在 Nonce 里混入一个暗中递增的页码 `seq = 0, 1, 2...`。邮递员只要敢重放、丢弃或调换任意一封信，接收方本地期望的 `seq` 对不上，AES-GCM 封条当场报错！

### 第 4 轮：死循环——箱子锁好了，钥匙怎么交到素未谋面的银行手里？
- **现状**：你和银行素未谋面，手里都没有那把 AES 密钥。
- **破坏方式**：
  1. 如果明文把 AES 密钥寄过去，邮递员直接顺走；
  2. 如果像老方案那样双方写死一把静态密钥（PSK），或者用银行的固定私钥解密钥，邮递员今天把你所有加密信录下来存硬盘，**三年后银行私钥一旦泄露，过去三年的历史密文瞬间全裸奔（没有前向保密 PFS）**！
- **被逼引入 → 临时密钥交换 ECDHE（X25519，Step 7）+ 密钥孵化器 HKDF（Step 5）**：
  - **X25519**：双方每次连接现造一对**一次性临时密钥**，当着邮递员的面交换 32 字节公钥，隔空算出同一份原始共享秘密 `SharedSecret`，握手完立刻烧毁临时私钥——哪怕三年后银行长期私钥泄露，历史流量也永远解不开（**前向保密 PFS**）！
  - **HKDF（基于 Step 4 的 HMAC-SHA256）**：原始共享秘密熵分布不均匀且只有一份，用 `HKDFExtract`（提纯）+ `HKDFExpand`（一母生多子）安全孵化出上面第 3 轮需要的 **4 份独立材料**（`ClientWriteKey/IV`、`ServerWriteKey/IV`）。

### 第 5 轮：坏邮递员站到中间，把双方的 X25519 公钥全掉包！（MITM）
- **现状**：纯 X25519 + HKDF + AES-GCM。
- **破坏方式**：还记得 **Step 5.4 的 MITM 攻击**吗？坏邮递员截住你发给银行的公钥 `cPub`，换成他自己的 `ePub` 发给银行；再截住银行发回来的 `sPub`，也换成 `ePub` 发给你！结果你以为在和银行加密对话，其实全程在和邮递员加密对话，他解密偷看改完再加密转发给银行，两边完全蒙在鼓里！
- **被逼引入 → 非对称数字签名（ECDSA，Step 7）+ 握手摘要 `TranscriptHash`（SHA-256，Step 3b）**：
  - 银行把整段握手对话（`ClientHello || ServerHello`，里面包含双方的 `cPub` 和 `sPub`）用 **SHA-256** 压成 32 字节指纹 **`TranscriptHash`**；
  - 用只有银行自己掌握的**长期私钥**对这个指纹盖章签字，发回 **`CertificateVerify`**！
  - 只要坏邮递员偷偷动了 `cPub` 或 `sPub` 哪怕 1 bit，指纹就会雪崩式变化，他又没有银行的长期私钥重新签字，客户端验签当场抓获！

### 第 6 轮：坏邮递员干脆自己刻一枚假玉玺，自称“我就是银行”！
- **现状**：银行用长期私钥签了 `CertificateVerify`，并把对应的长期公钥 `PK_server` 发给你验签。
- **破坏方式**：你第一次访问 `bank.example.com`，根本不认识真银行的 `PK_server` 长啥样！坏邮递员直接自己现造一对假公私钥，用假私钥签完 `CertificateVerify` 连同假公钥一起发给你——你拿他的假公钥去验他的假签名，居然“验签通过”！
- **被逼引入 → 信任锚 PKI / X.509 证书链（Root CA，Step 8.1 & 8.2）**：
  - 操作系统/浏览器出厂时内置了“公安局（**Root CA**）”的公钥；
  - 银行必须出示公安局用 CA 私钥盖了钢印的电子身份证（**X.509 证书**），上面白纸黑字写着：“公钥 `PK_server` 属于域名 `bank.example.com`”；
  - 客户端先拿本地 Root CA 公钥查验身份证真伪 + 核对域名（防假证），再用身份证里的真公钥验 `CertificateVerify`（防邮递员照抄真身份证去掉包 X25519 公钥）！

### 第 7 轮：最后两个实战补丁（防重放握手 & 托管多域名）
- **补丁 1：`ClientRandom` & `ServerRandom`** —— 每次握手双方各自塞 32 字节新鲜随机数进 `TranscriptHash`，防止坏邮递员把银行昨天签过的合法 `ServerFlight` 录下来今天重放。
- **补丁 2：`SNI (ServerName)`** —— 现实里一台云服务器 IP 往往同时托管着 50 个网站，客户端必须在第一条明文 `ClientHello` 里写明“我要找 `bank.example.com`”，服务器才知道该掏出哪张身份证！（*顺便彻底解释了 **Lab 4** 为什么能从加密连接里嗅探出域名！*）

---

### 一张全景总表：前面 7 步的零件如何完美咬合？

| 被逼出来的模块 | 出身 | 一句话作用 + 生活类比 | 少了它会被什么攻击打穿？ |
| :--- | :--- | :--- | :--- |
| **AES-128-GCM (AEAD)** | Step 3~4 | **带防伪封条的密码铁箱**：加密业务数据 + 防篡改 | 窃听明文、CTR 比特翻转篡改 |
| **`RecordNonce = baseIV ^ seq`** | Step 8.4 | **每封信暗藏递增页码** | 重放攻击、丢包/乱序攻击、GCM Nonce 复用崩溃 |
| **X25519 (ECDHE)** | Step 7.3 | **一次性隔空协商共享秘密**（用完即毁） | 钥匙无法在公网分发；长期私钥泄露导致历史流量裸奔（无 PFS） |
| **HMAC-SHA256 → HKDF** | Step 4.2 / 5.3 | **密钥孵化器**：`Extract` 提纯 + `Expand` 一母生 4 子（双向独立 Key/IV） | 共享秘密熵不均；双向共用 Key/IV 导致 Nonce 碰撞 |
| **SHA-256 (`TranscriptHash`)** | Step 3b | **握手全过程指纹**（绑定 `ClientHello \|\| ServerHello`） | 邮递员篡改握手参数或调包 X25519 公钥 |
| **ECDSA (`CertificateVerify`)** | Step 7.4 | **不可伪造的玉玺**：用服务端长期私钥对握手指纹签字 | MITM 照抄真证书并替换 X25519 公钥 |
| **X.509 证书 + Root CA** | **Step 8.1~8.2** | **公安局盖钢印的电子身份证**（绑定域名与公钥） | 黑客自己生成假公私钥冒充 `bank.example.com` |
| **`ClientRandom` / `SNI`** | **Step 8.4** | 新鲜防重放随机数 + 明文告知要找哪个网站 | 重放旧握手签名 / 虚拟主机不知道掏哪张证书 |

---

## 1. 端到端全链路：浏览器访问 `https://bank.example.com` 的 1-RTT 握手全过程

把上面 7 轮反推出来的模块全部拼在一起，就是真实 **TLS 1.3**（RFC 8446）的 **1-RTT 握手**（只需 1 个来回就进入加密传输，也是 **Lab 3b TLS-Fallback** 底层 `crypto/tls` 每次建连都在跑的流程）：

```text
  浏览器 Client (内置 Root CA 公钥)                     银行 Server (持有 X.509 证书 + 长期私钥)
  ────────────────────────────────                     ─────────────────────────────────────────
  [阶段 A：客户端打招呼]
  1. 现场生成临时 X25519 密钥对 (cPriv, cPub)
  2. 现场生成 32 字节随机数 ClientRandom
  3. 组装明文 ClientHello:
     { ServerName: "bank.example.com", ClientRandom, KeySharePub: cPub }
                 │
                 ├────────────────── (1) ClientHello (明文) ─────────────────►│
                 │                                                            │ [阶段 B：服务端验明正身 + 敲定密钥]
                 │                                                            │ 4. 现场生成临时 X25519 密钥对 (sPriv, sPub)
                 │                                                            │ 5. 现场生成 32 字节随机数 ServerRandom
                 │                                                            │ 6. 组装 ServerHello { ServerRandom, KeySharePub: sPub }
                 │                                                            │ 7. 算握手摘要 H = SHA256(ClientHello || ServerHello)
                 │                                                            │ 8. 用【长期私钥】对 H 做 ECDSA 签名 ──► CertVerifySig
                 │                                                            │ 9. 算共享秘密 S = X25519(sPriv, cPub)
                 │                                                            │ 10. 用 HKDF(S, H) 派生 4 把钥匙:
                 │                                                            │     ClientWriteKey/IV + ServerWriteKey/IV
                 │                                                            │
                 │◄─── (2) ServerFlight { ServerHello, CertDER, CertVerifySig }┤
                 │                                                            │
  [阶段 C：客户端双重安检 + 算出同一套钥匙]                                      │
  11. 查身份证（验链）：用本地 Root CA 验证 CertDER 是真的且域名 == "bank.example.com"
  12. 验本人签字（验签）：自己算 H = SHA256(ClientHello || ServerHello)，
      用证书里的 PK_server 验证 CertVerifySig！（防 MITM 偷换 cPub/sPub！）
  13. 算共享秘密 S = X25519(cPriv, sPub)（与服务端 S 逐字节一致！）
  14. 用 HKDF(S, H) 派生出完全一致的 4 把钥匙！
                 │                                                            │
  [阶段 D：正式加密收发 HTTP（记录层）]                                         │
  15. 发 "GET /balance HTTP/1.1"：                                            │
      Nonce = ClientWriteIV ^ seq(0)                                          │
      密文  = AES-128-GCM.Seal(ClientWriteKey, Nonce, 明文)                    │
                 ├────────────────── (3) 加密记录 #0 ────────────────────────►│ 16. 用 ClientWriteKey + ClientWriteIV^seq(0) 解密
                 │                                                            │ 17. 回复 "HTTP/1.1 200 OK ... 余额 10000"：
                 │◄───────────────── (4) 加密记录 #0 ─────────────────────────┤     用 ServerWriteKey + ServerWriteIV^seq(0) 加密
  18. 用 ServerWriteKey + ServerWriteIV^seq(0) 解密并渲染网页！                 │
```

> **顺手“开天眼”回扣 Mini-Gateway Labs**：
> - **Lab 3b（TLS-Fallback）** 为什么直接套一层真实 `crypto/tls` 就立刻拥有前向保密（PFS）？就是因为上面第 4 轮的**临时 X25519**，长期私钥只签了 `CertificateVerify`，从不参与会话密钥！
> - **Lab 4（SNI Sniffer）** 为什么能在不解密 HTTPS 的情况下拿到目标域名做规则分流？就是因为第 7 轮的 **`ClientHello` 明文 SNI**！

---

## 2. 文件地图与已提供代码的设计来由

| 文件 | 角色 | 说明 |
| :--- | :--- | :--- |
| [`minitls.go`](minitls.go) | **你的工作区** | 已提供协议结构体与 4 个无密码学负担的辅助件；待你实现 8.1 ~ 8.4 的证书、HKDF 派生、握手与加密记录层。 |
| [`minitls_test.go`](minitls_test.go) | **分步验收测试** | 逐关验收 8.1 ~ 8.4，包含双向通信、前向保密验证，以及 **MITM 偷换公钥被当场拦截** 实战验收！ |

**为什么 `minitls.go` 预先给你写好了这 4 个辅助件？**
- `WriteFrame` / `ReadFrame`：TCP 是无边界字节流（Lab 1/3 踩过的黏包坑），所以用「4 字节大端长度头 + 负载」切分每条消息；
- `WriteJSON` / `ReadJSON`：真实 TLS 1.3 用二进制 TLV 编码，手写起来全是繁琐的字节偏移；这里改用 JSON 序列化，让你把 100% 精力集中在**密码学握手逻辑**上；
- `ComputeTranscriptHash(ch, sh)`：保证客户端和服务端对 `ClientHello || ServerHello` 算出的 32 字节 SHA-256 摘要格式完全一致；
- `RecordNonce(baseIV, seq)`：1:1 还原 RFC 8446 的逐记录 Nonce 算法（把 64 位大端 `seq` 异或到 12 字节 `baseIV` 的末尾 8 字节），保证不会写错字节序。

---

## Step 8.1 & 8.2：搭建迷你 CA、签发与验证 X.509 服务端证书

### 原理精讲：一张 X.509 证书里到底装了什么？

可以把 X.509 证书想象成**派出所（CA）颁发的电子身份证**：

```text
┌──────────────────────────────────────────────────────────┐
│  X.509 服务端证书 (bank.example.com)                      │
├──────────────────────────────────────────────────────────┤
│  1. 主体身份 (Subject / SAN DNSNames): "bank.example.com" │
│  2. 有效期 (NotBefore ~ NotAfter):     2026 ~ 2027        │
│  3. 服务端公钥 (PublicKey):            PK_server (P-256)  │
│  4. 用途限制 (KeyUsage / ExtKeyUsage): 仅限服务器身份认证   │
├──────────────────────────────────────────────────────────┤
│  5. CA 的防伪钢印 (Signature):                            │
│     ECDSA_Sign(CA_PrivKey, SHA256(上面 1~4 全部内容))     │
└──────────────────────────────────────────────────────────┘
```

#### X.509 术语与 Go 字段速查表（写代码前扫一眼）

| 术语 / Go 字段 | 大白话解释 |
| :--- | :--- |
| **`DER`** | 证书的**二进制原始字节格式**（而平时见到的 `-----BEGIN CERTIFICATE-----` 即 `PEM`，只是把 DER 做了 Base64 文本编码）。 |
| **`SAN` (`DNSNames`)** | Subject Alternative Name，现代浏览器/Go 校验域名**只看这个字段**（旧的 `CommonName` 已废弃），里面列出该证书合法对应的域名列表。 |
| **`IsCA` & `BasicConstraintsValid`** | 标记“这张证书是不是公安局（CA），有没有权力给别人发证”。普通网站证书必须为 `false`，否则拿到一张网站证书就能冒充 CA 给任意网站发假证！ |
| **`KeyUsage` / `ExtKeyUsage`** | 声明钥匙的**权限边界**：CA 证书需要 `KeyUsageCertSign`（签发证书权限）；服务端叶证书需要 `KeyUsageDigitalSignature` + `ExtKeyUsageServerAuth`（HTTPS 服务端认证权限）。 |
| **`SerialNumber`** | 证书编号（类似身份证号），同一 CA 签发的每张证书应有唯一正整数编号。 |
| **`ASN.1`** | 一种跨语言的二进制编码规范，X.509 证书和 `ecdsa.SignASN1` 打包 `(r, s)` 都在用它。 |

### 实现要点（标准库 `crypto/x509`）

- **`GenerateSelfSignedCA(commonName string)`**：
  1. 用 `ecdsa.GenerateKey(elliptic.P256(), rand.Reader)` 生成 CA 密钥对；
  2. 填 `x509.Certificate` 模板：`SerialNumber: big.NewInt(1)`、`Subject: pkix.Name{CommonName: commonName}`、`NotBefore: time.Now().Add(-time.Hour)`、`NotAfter: time.Now().Add(24 * time.Hour)`、`IsCA: true`、`BasicConstraintsValid: true`、`KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageCRLSign`；
  3. 调 `x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)` 自签（模板和签发者都是自己），再 `x509.ParseCertificate(der)` 返回。
- **`IssueServerCert(caCert, caKey, dnsName)`**：
  1. 生成服务端 P-256 密钥对；
  2. 模板里填 `SerialNumber: big.NewInt(2)`、`DNSNames: []string{dnsName}`、`NotBefore`/`NotAfter`、`KeyUsage: x509.KeyUsageDigitalSignature`、`ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}`；
  3. 用 **`caCert` 作为签发者、`caKey` 作为签名私钥**、**`&serverPriv.PublicKey` 作为证书里的公钥** 调 `x509.CreateCertificate`，返回 DER 字节与服务端私钥。
- **`VerifyServerCert(certDER, rootCA, serverName)`**：
  1. `x509.ParseCertificate(certDER)`；
  2. 创建 `roots := x509.NewCertPool()` 并 `roots.AddCert(rootCA)`；
  3. 调 `cert.Verify(x509.VerifyOptions{Roots: roots, DNSName: serverName, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}})`！

### 动手写代码并验收

```bash
go test -v ./crypto/step08_minitls -run TestCAAndServerCert
```

---

## Step 8.3：基于握手摘要派生双向会话密钥 `DeriveSessionKeys`

### 原理精讲

直接复用你 Step 5 亲手写的 **`step05_dh.HKDFExtract`** 与 **`step05_dh.HKDFExpand`**！
1. 先提纯：`prk := step05_dh.HKDFExtract(nil, sharedSecret)`
2. 再用 4 个不同的上下文标签（把 `transcriptHash` 拼在标签末尾，强绑定本次握手）分别派生出 4 份材料：
   - `ClientWriteKey`（16 字节）：`info = append([]byte("mini-tls13 c write key"), transcriptHash...)`
   - `ServerWriteKey`（16 字节）：`info = append([]byte("mini-tls13 s write key"), transcriptHash...)`
   - `ClientWriteIV`（12 字节）：`info = append([]byte("mini-tls13 c write iv"), transcriptHash...)`
   - `ServerWriteIV`（12 字节）：`info = append([]byte("mini-tls13 s write iv"), transcriptHash...)`

### 动手写代码并验收

```bash
go test -v ./crypto/step08_minitls -run TestDeriveSessionKeys
```

---

## Step 8.4：拼装完整 1-RTT `Mini-TLS 1.3` 握手与 AES-GCM 加密记录层

### 实现要点

对照上面第 2 节的 1-RTT 全链路图，把 4 个函数拼起来：
1. **`ServerHandshake(conn, certDER, serverPriv)`**：
   - `ReadJSON(conn, &ch)` 读 `ClientHello` → 用 `ecdh.X25519().NewPublicKey(ch.KeySharePub)` 解析对端公钥；
   - 生成服务端临时 X25519 密钥对 + `rand.Read(sh.ServerRandom[:])` → 构造 `ServerHello`；
   - 算 `transcriptHash := ComputeTranscriptHash(ch, sh)`；
   - 用服务端长期私钥 `ecdsa.SignASN1(rand.Reader, serverPriv, transcriptHash)` 生成 `CertVerifySig`；
   - `WriteJSON(conn, ServerFlight{Hello: sh, CertDER: certDER, CertVerifySig: sig})`；
   - 算 `sharedSecret, err := sPriv.ECDH(cPub)` → `DeriveSessionKeys(sharedSecret, transcriptHash)` → 组装并返回 `*MiniTLSConn`（注意方向：服务端的 **`write`** 用 `ServerWriteKey/IV`，**`read`** 用 `ClientWriteKey/IV`，并把 `Keys: keys` 存好！）。
2. **`ClientHandshake(conn, serverName, rootCA)`**：
   - 生成客户端临时 X25519 密钥对 + `rand.Read(ch.ClientRandom[:])` → 构造 `ClientHello` 并 `WriteJSON(conn, ch)`；
   - `ReadJSON(conn, &flight)` 读回 `ServerFlight`；
   - **验链**：`cert, err := VerifyServerCert(flight.CertDER, rootCA, serverName)`；
   - **验签**：从 `cert.PublicKey` 断言出 `*ecdsa.PublicKey`，算 `transcriptHash := ComputeTranscriptHash(ch, flight.Hello)`，调 `ecdsa.VerifyASN1(pubKey, transcriptHash, flight.CertVerifySig)`——**若返回 `false`，立刻返回 `ErrCertVerifyFailed`！**
   - 用 `ecdh.X25519().NewPublicKey(flight.Hello.KeySharePub)` 解析服务端公钥 → 算 `sharedSecret` → `DeriveSessionKeys` → 组装并返回 `*MiniTLSConn`（客户端的 **`write`** 用 `ClientWriteKey/IV`，**`read`** 用 `ServerWriteKey/IV`，并存好 `Keys: keys`！）。
3. **`SendRecord(plaintext)` / `RecvRecord()`**：
   - 发送：`nonce := RecordNonce(c.writeIV, c.writeSeq)` → `step04_aead.SealAESGCM(c.writeKey, nonce, plaintext, nil)` → `WriteFrame(c.conn, ciphertext)` → `c.writeSeq++`；
   - 接收：`ciphertext, err := ReadFrame(c.conn)` → `nonce := RecordNonce(c.readIV, c.readSeq)` → `step04_aead.OpenAESGCM(c.readKey, nonce, ciphertext, nil)` → `c.readSeq++`！

### 终极验收（双向加密 + 前向保密 + MITM 当场抓获！）

```bash
# 1. 双向加密通信与前向保密（PFS）验收
go test -race -v ./crypto/step08_minitls -run TestMiniTLSHandshakeAndRecord

# 2. MITM 偷换 X25519 公钥被 CertificateVerify 当场拦截验收
go test -race -v ./crypto/step08_minitls -run TestMiniTLSMITMBlocked
```

跑通这一步，你就从最古老的 DES 比特置换，一路亲手走通了现代 HTTPS / TLS 1.3 的完整密码学栈！现在回到 [**Lab 3b（TLS-Fallback）**](../../netstack/lab03b_tls_fallback/README.md) 和 [**Lab 4（DNS & TLS SNI 嗅探）**](../../netstack/lab04_dns_sniffer/README.md)，整个世界都彻底清晰了！
