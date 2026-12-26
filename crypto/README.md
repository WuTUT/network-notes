# 密码学微型实战系列：从 DES 到 AEAD，再到 Mini-TLS 1.3（✅ 已完成）

> **专题状态**：第一季（Step 1 ~ Step 4）与第二季（Step 5 ~ Step 8）均已全部完成并通过测试。  
> 返回仓库总览：[计算机网络动手笔记](../README.md)  
> 本系列位于独立的 `crypto/` 目录下，目标很纯粹：**用最少的前置数学知识、偏工程直觉的讲解、通过亲手写代码 + 真实攻击复现，从最经典的 DES 一路走到现代 AEAD（AES-GCM），再向非对称加密跃迁，最终亲手跑通 Mini-TLS 1.3 握手，无缝衔接 [`netstack/`](../netstack/README.md) 专题中的加密隧道、TLS Fallback 协议复用与 ClientHello SNI 嗅探！**

---

## 第一季（Step 1 ~ Step 4）：对称加密、哈希与 AEAD

现代安全传输协议（TLS 1.3 / WireGuard / QUIC）里几乎到处都是 `AES-GCM` 或 `ChaCha20-Poly1305`。如果你直接去看它们的文档，会冒出一堆名词：*分组密码、Feistel、SPN、填充、IV、CTR、MAC、Nonce 复用灾难、AEAD……*

与其死记硬背，不如沿着密码学真实的历史演进，每一步只解决上一代留下的**一个致命痛点**：

```text
[Step 1] DES 单块加解密
   解决：如何把固定的 8 字节数据彻底打乱，并且能无损还原？
   痛点：真实消息不止 8 字节，长消息怎么加密？
     │
     ▼
[Step 2] 分组工作模式（ECB → CBC → CTR）
   解决：如何用固定块密码加密任意长度的数据流？
   痛点：DES 的 56-bit 密钥太短、64-bit 分组太小，软件实现太慢。
     │
     ▼
[Step 3] 从 DES 跃迁到 AES
   解决：更安全的 128-bit 分组、128/256-bit 密钥与面向软件/硬件优化的 SPN 结构。
   痛点：哪怕换成了最强的 AES-CBC 或 AES-CTR，“只加密”依然会被中间人精准篡改明文！
     │
     ▼
[Step 4] 认证加密（MAC → AEAD / AES-GCM）
   解决：同时保证「机密性（看不懂）」与「完整性（改不动）」。
   出口：彻底理解 Nonce、AAD、Auth Tag，无缝衔接 netstack 专题 Lab 3（AEAD 加密隧道）！
   遗留痛点：双方必须提前共享密钥（PSK）——陌生人怎么在公网上协商密钥？且 PSK 泄露会导致历史流量全裸奔！
```

---

## 第二季（Step 5 ~ Step 8）：非对称加密、数字签名与 Mini-TLS 1.3

```text
[Step 5] 密钥交换的魔法：Diffie-Hellman (DH) + HKDF
   解决：素未谋面的双方，如何在全明文公网上凭空协商出同一把对称密钥？
   痛点：纯 DH 只能防被动窃听，防不了主动中间人（MITM）把双方公钥调包！
     │
     ▼
[Step 6] 公钥加密与数字签名：RSA
   解决：私钥签名、公钥验签，解决“怎么证明这个公钥/消息真的是对方发的？”
   痛点：RSA 密钥太长太慢（2048~4096 bit），且 RSA 密钥交换没有前向保密（PFS）。
     │
     ▼
[Step 7] 现代密码学的基石：椭圆曲线（玩具曲线直觉 + X25519 + ECDSA 陷阱）
   解决：用 256-bit 达到 RSA 3072-bit 的安全强度，高速支撑每次连接临时协商密钥（ECDHE）。
   痛点：就算有了 ECDHE + 签名，怎么确认服务器发来的公钥属于 example.com 而不是黑客自签的？
     │
     ▼
[Step 8] 信任链与大合龙：X.509 证书 + Mini-TLS 1.3 握手
   解决：用 CA / X.509 证书锚定信任，把 X25519 + HKDF + 签名 + AES-GCM 拼成完整 1-RTT 握手！
   出口：彻底打通 netstack 专题 Lab 3b（TLS Fallback 协议复用）与 Lab 4（ClientHello SNI 嗅探）！
```

---

## 系列规划

### 第一季：对称密码学与哈希（衔接 `netstack` Lab 3：AEAD 加密隧道）

| 步骤 | 目录 | 主题 | 你将亲手实现 / 验证什么 | 状态 |
| :--- | :--- | :--- | :--- | :--- |
| **Step 1** | [`step01_des/`](step01_des/README.md) | **DES 单块加解密** | 比特置换、16 轮密钥编排、Feistel 轮函数（E / S-Box / P）、加解密与 Go 标准库 `crypto/des` 对拍、雪崩效应实验 | **已完成** |
| **Step 2** | [`step02_modes/`](step02_modes/README.md) | **分组工作模式** | 基于块密码手写 ECB / PKCS#7 填充 / CBC / CTR，亲眼观察 ECB 模式泄露与 IV 的作用 | **已完成** |
| **Step 3** | [`step03_aes/`](step03_aes/README.md) | **DES → AES 跃迁** | 对比 Feistel 与 SPN（SubBytes / ShiftRows / MixColumns / AddRoundKey），手写 AES-128 加密并直接接入 Step 2 的 CTR 与标准库对拍 | **已完成** |
| **Step 3b** | [`step03b_hash/`](step03b_hash/README.md) | **密码学哈希与 SHA-256（支线）** | 手写纯 Go 的 SHA-256（与标准库对拍）+ 亲手复现长度扩展攻击 | **已完成** |
| **Step 4** | [`step04_aead/`](step04_aead/README.md) | **比特翻转攻击与 AEAD** | 复现对 CTR 的无密钥密文篡改攻击，手写 HMAC-SHA256 与 Encrypt-then-MAC，直通标准库 AES-GCM | **已完成** |

### 第二季：非对称密码学与 Mini-TLS 1.3（衔接 `netstack` Lab 3b TLS-Fallback / Lab 4 SNI 嗅探）

| 步骤 | 目录 | 主题 | 你将亲手实现 / 验证什么 | 状态 |
| :--- | :--- | :--- | :--- | :--- |
| **Step 5** | [`step05_dh/`](step05_dh/README.md) | **Diffie-Hellman 与 HKDF** | 手写快速模幂、经典 DH 密钥协商、基于 Step 4 HMAC 的 HKDF，并亲手复现 DH 中间人（MITM）攻击 | **已完成** |
| **Step 6** | [`step06_rsa/`](step06_rsa/README.md) | **RSA 与数字签名** | 手写扩展欧几里得求模反元素、教科书 RSA 加解密/签名、复现密文延展性攻击，并对接标准库 RSA-PSS | **已完成** |
| **Step 7** | [`step07_ecc/`](step07_ecc/README.md) | **椭圆曲线、X25519 与签名陷阱** | 手写玩具素数域椭圆曲线点加/标量乘与 Toy-ECDH，调用标准库 X25519，并复现 ECDSA Nonce 复用秒解私钥攻击 | **已完成** |
| **Step 8** | [`step08_minitls/`](step08_minitls/README.md) | **X.509 信任链与 Mini-TLS 1.3** | 签发与校验证书链、基于握手摘要派生双向会话密钥，在 `net.Pipe` 上跑通完整 1-RTT 握手并拦截 MITM | **已完成** |

---

## Code Review 复盘与专题深挖

在动手实现各阶段密码学算法的过程中，额外沉淀了以下 Code Review 复盘记录与专题深度解析文档：

| 文档 | 对应步骤 | 核心内容 |
| :--- | :--- | :--- |
| [`step02_modes/CODE_REVIEW.md`](step02_modes/CODE_REVIEW.md) | Step 2（分组工作模式） | PKCS#7 边界校验、CBC/CTR 实现细节与常见隐患复盘 |
| [`step03_aes/CODE_REVIEW.md`](step03_aes/CODE_REVIEW.md) | Step 3（AES-128） | 有限域乘法、轮密钥扩展与状态矩阵布局 Code Review |
| [`step03b_hash/CODE_REVIEW.md`](step03b_hash/CODE_REVIEW.md) | Step 3b（SHA-256） | 消息填充边界、压缩函数与长度扩展攻击实现复盘 |
| [`step04_aead/CODE_REVIEW.md`](step04_aead/CODE_REVIEW.md) | Step 4（HMAC & AEAD） | HMAC / Encrypt-then-MAC / AES-GCM 边界与常量时间比较复盘 |
| [`step04_aead/MAC_DEEP_DIVE.md`](step04_aead/MAC_DEEP_DIVE.md) | Step 4（专题深挖） | MAC 的本质、CBC-MAC vs HMAC vs Poly1305/GHASH 与认证加密演化 |

---

## 学习方式：看一点原理，写一点代码

每个 Step 内部都拆成了 **4 个微步骤（Micro-Steps）**，推荐按如下节奏推进：

1. **读一小节原理**：看清这一小步要解决的问题，以及用具体小数字推演的变换过程。
2. **写一小段代码**：只实现当前微步骤对应的 1~2 个函数，不必一口气啃完整套算法。
3. **跑一次定向测试**：用 `go test -v ./crypto/stepXX_xxx -run Test...` 立刻验证当前小步，全绿再看下一节。

本系列第一季（对称密码与 AEAD）与第二季（非对称密码与 Mini-TLS 1.3）已全部完成！运行全套测试：

```bash
go test -race -v ./crypto/...
```
