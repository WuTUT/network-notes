# 计算机网络动手笔记

> 个人学习与实验记录，涵盖 Linux 网络系统编程、应用密码学与实时 Web 通信协议。  
> 仓库内所有专题均坚持**「问题先行 → 真实数据端到端追踪 → 前置工具实操 → 极简骨架 + 本地闭环测试」**的学习与设计方法论（详见 [`docs/lessons_learned.md`](docs/lessons_learned.md)）。

---

## 专题总览

| 专题目录 | 主题 | 核心覆盖内容 | 状态 |
| :--- | :--- | :--- | :--- |
| [**`netstack/`**](netstack/README.md) | **Linux 网络系统编程与 L3-L7 流量网关** | Mixed Port（RFC 1928 SOCKS5 / HTTP CONNECT）、规则路由与并发探活、AEAD 分帧与多路复用、TLS 协议复用与 Fallback、本地 DNS/Fake-IP 与 TLS SNI 无损解析、Linux TUN 虚拟网卡与 `SO_MARK` 策略路由 | **✅ 已完成** |
| [**`crypto/`**](crypto/README.md) | **应用密码学微型实战** | DES、ECB/CBC/CTR、AES-128、SHA-256 与长度扩展攻击、HMAC/AEAD 比特翻转攻击、DH/HKDF、RSA、ECC/X25519、X.509 信任链与 Mini-TLS 1.3 | **✅ 已完成** |
| [**`websocket/`**](websocket/README.md) | **实时 Web 通信与 WebSocket** | 前置学习（第一性原理、RFC 阅读法、RFC 6202、WHATWG SSE）+ RFC 6455/7692 协议栈与进阶实验（Lab 1~5 已完成，Lab 6~8 就绪） | **🚧 进行中 (5/8)** |

---

## 仓库目录结构

```text
.
├── go.mod                      # Go 模块定义 (network-labs, Go 1.25)
├── README.md                   # 仓库总览（本文件）
├── AGENTS.md                   # 教程与实验编写护栏（AI 协作规范）
├── docs/
│   └── lessons_learned.md      # 跨项目可复用的技术教程与 Coding Lab 设计方法论
├── netstack/                   # [已完成] Linux 网络系统编程与 L3-L7 网关实验（含每章独立 HANDSON.md）
│   ├── README.md               # 网络系统编程专题总览
│   ├── PLAN.md                 # 课程设计规划
│   ├── core/                   # Lab 0: 公共核心抽象（Metadata / Outbound）
│   ├── lab00_setup/            # Lab 0: 脚手架与核心抽象（README + HANDSON + 测试）
│   ├── lab01_inbound/          # Lab 1: Mixed Port 入站协议（SOCKS5 / HTTP CONNECT / Relay）
│   ├── lab02_router/           # Lab 2: 规则路由引擎与策略组（懒 DNS / URL-Test）
│   ├── lab03_tunnel/           # Lab 3: AEAD 加密分帧隧道与多路复用（Mux）
│   ├── lab03b_tls_fallback/    # Lab 3b: TLS 协议复用与 PeekConn Fallback 回落
│   ├── lab04_dns_sniffer/      # Lab 4: 本地 UDP DNS、RFC 2544 地址池与无损 TLS SNI 解析
│   ├── lab05_tun/              # Lab 5: Linux TUN 虚拟网卡、L3/L4 报文解析与 SO_MARK 策略路由
│   ├── docs/                   # Linux 工具准备清单、WSL 2 网络架构延伸实操
│   └── tools/                  # 辅助脚本与网络体检工具
├── crypto/                     # [已完成] 应用密码学实战（Step 1 ~ Step 8，含 Code Review 记录）
│   ├── README.md               # 密码学专题总览
│   ├── step01_des/             # Step 1: DES 单块加解密
│   ├── step02_modes/           # Step 2: 分组工作模式（ECB / CBC / CTR）
│   ├── step03_aes/             # Step 3: AES-128 与 SPN 结构
│   ├── step03b_hash/           # Step 3b: SHA-256 与长度扩展攻击
│   ├── step04_aead/            # Step 4: 比特翻转攻击、HMAC 与 AEAD（AES-GCM）
│   ├── step05_dh/              # Step 5: Diffie-Hellman、HKDF 与 MITM 攻击
│   ├── step06_rsa/             # Step 6: RSA 加解密、签名与延展性攻击
│   ├── step07_ecc/             # Step 7: 椭圆曲线、X25519 与 ECDSA Nonce 复用陷阱
│   └── step08_minitls/         # Step 8: X.509 信任链与 Mini-TLS 1.3 握手
└── websocket/                  # [核心已完成 / 进阶就绪] 实时 Web 通信与 WebSocket 专题（前置学习 + Lab 1~8）
    ├── README.md               # WebSocket 专题总览
    ├── CODE_REVIEW.md          # Lab 1 ~ Lab 5 代码 Review 问题清单
    ├── prereq/                 # 前置学习项（第一性原理、RFC 阅读法、RFC 6202、WHATWG SSE）
    ├── lab01_framing/          # Lab 1: RFC 6455 二进制帧编解码、掩码与线格式合规
    ├── lab02_handshake/        # Lab 2: HTTP/1.1 Upgrade 握手、CSWSH 防护与无损 Hijack
    ├── lab03_conn/             # Lab 3: 分片重组、跨分片 UTF-8、控制帧插队与优雅关闭 FSM
    ├── lab04_concurrency/      # Lab 4: 读写泵并发模型、有界背压、心跳黑洞检测与 BinaryStream 隧道
    ├── lab05_streaming/        # Lab 5: 流式零拷贝 API（NextReader/NextWriter）与 Fail-Fast UTF-8 DFA
    ├── lab06_compression/      # Lab 6: RFC 7692 permessage-deflate 压缩扩展与解压炸弹防御
    ├── lab07_hub/              # Lab 7: 多房间广播网关 Hub、慢消费者摘除、Drain 停服与抗惊群 Backoff
    └── lab08_perf/             # Lab 8: 64-bit 字长 XOR 掩码、sync.Pool 零分配帧编解码与 Benchmark
```

---

## 快速验证

所有实验测试均为**纯本地闭环**（不依赖公网或外部服务），可一键运行全仓验证：

```bash
# 运行全仓所有单元测试（建议开启 -race 检测并发数据竞争）
go test -race ./...

# 按专题单独运行
go test -race -v ./netstack/...
go test -race -v ./crypto/...
go test -race -v ./websocket/...
```
