# Lab 4：全双工并发模型、有界背压、心跳探活与字节流隧道适配（Concurrency, Backpressure & Stream）

> **动手写代码前强烈建议先做 5 分钟实操**：阅读 [Lab 4 前置实操手册](./HANDSON.md)，亲眼复现慢消费者阻塞全服与 `io.Reader` 短缓冲切分问题。  
> **终局收官**：这是整个 RFC 6455 WebSocket 专题的压轴 Lab！你将把 **Lab 1（帧层）+ Lab 2（握手层）+ Lab 3（会话状态机）** 完整串联起来，并补齐生产系统最关键的最后三块拼图：**并发读写泵与背压控制、心跳黑洞检测、以及可承载代理/RPC 隧道的 `io.ReadWriteCloser` 流适配器**。

---

## 目录

1. [一、为什么 Lab 3 的 `Conn` 还不能直接上生产？三个真实工程灾难](#一为什么-lab-5-的-conn-还不能直接上生产三个真实工程灾难)
2. [二、全景图与术语速查表（阅读零突兀）](#二全景图与术语速查表阅读零突兀)
3. [三、端到端追踪：一次 100 并发写 + 慢消费者淘汰 + 黑洞摘除的完整生命周期](#三端到端追踪一次-100-并发写--慢消费者淘汰--黑洞摘除的完整生命周期)
4. [四、并发不变量与资源泄漏威胁模型](#四并发不变量与资源泄漏威胁模型)
5. [五、文件地图与已提供代码的设计缘由](#五文件地图与已提供代码的设计缘由)
6. [六、接口契约、设计缘由与思考脚手架（无伪代码剧透）](#六接口契约设计缘由与思考脚手架无伪代码剧透)
7. [七、测试分层、验收命令与并发调试手册](#七测试分层验收命令与并发调试手册)
8. [八、工程权衡与主流生产库对照](#八工程权衡与主流生产库对照)
9. [九、深度思考题](#九深度思考题)

---

## 一、为什么 Lab 3 的 `Conn` 还不能直接上生产？三个真实工程灾难

经过 Lab 1 ~ Lab 3，你已经拥有了一个严格符合 RFC 6455 规范的 WebSocket 协议栈。但如果你直接拿着 `lab01_conn.Conn` 去搭建一个万人在线的实时行情推送、协同编辑或 WebSocket 代理网关，上线第一天就会遇到三个教科书级别的工程灾难：

1. **灾难一：慢消费者拖垮全服（Head-of-Line Blocking & OOM）**
   - 广播循环里如果直接同步调用 `conn.WriteMessage`，只要有 1 个弱网用户的 TCP 发送缓冲满了，写操作就会阻塞几十秒，连带卡死其他 9,999 个健康用户；如果改为给每个连接开“无界缓冲队列”，慢用户积压的消息又会在几分钟内把服务器内存撑爆（OOM）。
2. **灾难二：NAT 静默断链导致僵尸协程泄漏（Half-Open Blackhole）**
   - 手机切飞行模式或家用路由器 NAT 表项过期时，对端**根本不会发 TCP `FIN` 或 `RST`**。如果服务端只傻等 `ReadMessage()`，这条连接对应的读协程、写协程和会话内存会永远挂在那里直到进程重启。
3. **灾难三：面向消息 vs 面向字节流的阻抗不匹配**
   - 许多上层系统（如 [Mini-Gateway 代理隧道](../../netstack/lab01_tunnel/README.md)、SSH、自定义二进制 RPC）期待的是标准 `io.ReadWriteCloser` / `net.Conn` 字节流接口，而不是一条条带 `Opcode` 的离散 WebSocket 消息。

本 Lab 通过两个正交组件解决全部三大难题：**`Peer`（并发泵 + 有界背压 + 心跳探活）** 与 **`BinaryStream`（二进制消息 ↔ 字节流无损适配器）**。

---

## 二、全景图与术语速查表（阅读零突兀）

### 2.1 `Peer` 并发流水线与 `BinaryStream` 架构全景

> **形象类比：高并发快递中转站（`Peer`）与集装箱拆箱口（`BinaryStream`）**
> - **`Peer`** 给每条连接配了 **2 个专职员工 + 1 个质检闹钟**：
>   - **收件员（Read Pump）**：专职从 `Conn.ReadMessage()` 源源不断收件并按序递给 `OnMessage`；
>   - **发件员（Write Pump）**：守在**固定容量的待发货架（Bounded Send Queue）**前逐件装车发货；货架一旦堆满，前台 `Send()` 立刻拒收报 `ErrSlowConsumer`，绝不把大厅堵死！
>   - **质检闹钟（Heartbeat Monitor）**：每隔 `PingInterval` 发一次探活电话，只要收到 `Pong` 就刷新“最后存活时间”；超过 `PongTimeout` 没回音，立刻拉闸停工并通知收/发件员同时下班（关闭 `Done()`）！
> - **`BinaryStream`** 则像**集装箱拆箱传送带**：把离散的 `OpBinary` 大箱子拆成上层 `io.Reader` 每次要的任意小块字节，反向把上层写的字节打成 `OpBinary` 箱子发走。

```text
  多业务协程并发调用 Send(msg)
        │  (非阻塞入队；满则返回 ErrSlowConsumer)
        ▼
  ┌─────────────────────────┐          ┌───────────────────────────┐
  │ 有界出站队列 (cap = N)    │          │ 心跳监控 (Ping / Pong)     │
  └────────────┬────────────┘          │ • 定时触发 Ping            │
               │                       │ • OnPong 刷新最后活跃时间  │
               ▼                       │ • 超时 -> ErrHeartbeatTimeout
     ┌──────────────────┐              └─────────────┬─────────────┘
     │ Write Pump 协程   │                            │ 触发统一停机
     └─────────┬────────┘                            ▼
               │ WriteMessage / Ping      ┌────────────────────────┐
               ▼                          │ 统一生命周期协调 (Close) │
    ┌─────────────────────┐               │ • 幂等关闭底层 Conn     │
    │   lab01_conn.Conn   │◄──────────────┤ • 等待全部协程退出       │
    └──────────┬──────────┘               │ • 关闭 Done() 通道      │
               │ ReadMessage              └────────────────────────┘
               ▼
     ┌──────────────────┐
     │  Read Pump 协程   │ ──► OnMessage(msg) (单协程串行保序回调)
     └──────────────────┘
```

### 2.2 本节核心术语速查表

| 术语 / 机制 | 工程含义 | 一句话直觉解释 |
| :--- | :--- | :--- |
| **背压（Backpressure）** | 流量控制策略 | 下游消费不过来时，通过**有界队列**向上游传递压力（拒绝新消息或断开慢消费者），守住内存红线。 |
| **半开连接 / 黑洞（Half-Open / Blackhole）** | TCP 状态不一致 | 一端已断电或 NAT 映射失效，另一端内核仍以为 `ESTABLISHED`，`Read` 会无限期阻塞。 |
| **读写泵（Read/Write Pump）** | Go 经典并发模式 | 将单条连接的读循环与写循环拆到两个独立 goroutine，中间通过 channel 与 `close` 信号协调，实现真·全双工。 |
| **优雅收敛（Structured Shutdown）** | 防协程泄漏 | 无论谁先出错（读失败、写失败、心跳超时、主动 `Close`），都汇入同一套幂等停机路径，确保所有内部协程在 `Done()` 关闭前全部退出。 |
| **短读（Short Read）** | `io.Reader` 契约 | 调用 `Read(p)` 时允许返回 `0 < n <= len(p)` 且 `err == nil`；但绝不允许丢弃本次消息中尚未读完的尾部字节。 |

---

## 三、端到端追踪：一次 100 并发写 + 慢消费者淘汰 + 黑洞摘除的完整生命周期

### 3.1 黑洞连接摘除时序

```text
t = 0ms     Peer.Start() 启动 ReadPump、WritePump 与 Heartbeat 监控；记录 lastPong = t0
t = 30ms    Ping 定时器触发 -> 向黑洞对端发送 Ping (内核缓冲接收，对端静默不回)
t = 60ms    Ping 定时器再次触发 -> 发送第 2 个 Ping (对端仍静默)
t = 90ms    超过 PongTimeout(90ms) 仍未收到任何 Pong！
            -> 监控协程记录根因 err = ErrHeartbeatTimeout
            -> 调用内部停机：关闭底层 Conn（立即唤醒阻塞在 ReadMessage 中的 ReadPump！）
            -> 通知 WritePump 退出循环
t = 91ms    ReadPump、WritePump、Heartbeat 全部退出 -> wg.Wait() 返回 -> 触发 OnClose(err) -> close(done)！
```

> **关键顿悟**：为什么必须通过**关闭底层 `Conn`** 来唤醒 `ReadPump`？因为 Go 的 `Read()` 是阻塞系统调用，无法放进 `select` 里和 `<-stopCh` 一起等！只有关闭底层连接（或设置过去时间的 ReadDeadline），阻塞的 `ReadMessage()` 才会立刻返回错误并让 `ReadPump` 干净退出。

---

## 四、并发不变量与资源泄漏威胁模型

| 并发不变量 | 如果做错了会发生什么？（经典 Go 并发事故） |
| :--- | :--- |
| **1. `Send` 绝不向已关闭 channel 发送（防 panic）** | 如果用 `close(sendCh)` 来通知 WritePump 退出，而另一协程恰好正在 `Send()` 里执行 `sendCh <- msg`，Go 运行时会直接 **panic: send on closed channel** 炸毁整个服务进程！ |
| **2. `Send` 在队列满时必须非阻塞立即返回** | 如果 `Send` 阻塞等待队列空位，调用方（例如广播协程或 `OnMessage` 回调）就会被慢消费者拖死，甚至在「读泵回调里自己调 `Send` 回显」时直接引发**单连接自死锁**！ |
| **3. 停机时绝不能残留任何 goroutine（零泄漏）** | 若只关了 `ReadPump` 忘了叫醒 `WritePump`，或者 `Heartbeat` 协程的 `time.Ticker` 没 `Stop()`，每断开 1 万个客户端就会永久泄漏 1 万个 goroutine。`<-peer.Done()` 就是验证全部内部协程已彻底退出的铁证。 |
| **4. 根因错误不能被后续关闭噪音覆盖** | 当心跳超时先触发停机后，`ReadPump` 会因为底层连接被关而收到 `net.ErrClosed`；`Peer.Err()` 必须保留**第一个**真实根因（`ErrHeartbeatTimeout`），而不是被后到的 `net.ErrClosed` 覆盖掉！ |
| **5. `BinaryStream.Read` 遇到对端正常关闭应返回 `io.EOF`** | 标准 `io.Copy` / `io.ReadAll` 依赖 `io.EOF` 判断流正常结束。当底层 `lab01_conn.Conn.ReadMessage()` 返回 `*lab01_conn.CloseError` 或 `io.EOF` 时，`BinaryStream.Read` 应平滑映射为 `io.EOF`！ |

---

## 五、文件地图与已提供代码的设计缘由

### 5.1 文件地图

| 文件 | 状态 | 职责说明 |
| :--- | :--- | :--- |
| [protocol.go](./protocol.go) | **已提供** | 定义 `Message`、`PeerConfig`、`DefaultSendQueueSize` 及全部哨兵错误 |
| [peer.go](./peer.go) | **待你实现** | 仅含最小可编译空壳，由你自主设计内部通道、同步原语、读写泵与心跳监控 |
| [stream.go](./stream.go) | **待你实现** | 仅含最小可编译空壳，由你自主设计 `BinaryStream` 内部剩余缓冲并实现 `io.ReadWriteCloser` |
| [concurrency_test.go](./concurrency_test.go) | **已提供** | 全栈（Lab 1+4+5+6）并发压测、慢消费者背压、黑洞心跳检测、健康保活与 13B 短读隧道测试 |
| [HANDSON.md](./HANDSON.md) | **已提供** | 零依赖前置实操手册，复现慢消费者阻塞与短缓冲字节流切分 |

### 5.2 为什么这样划分 `Peer` 和 `BinaryStream`？

- **`Peer` 面向消息驱动应用**（聊天室、实时看板、游戏同步、推送网关）：强调**多生产者并发安全发送 + 非阻塞背压 + 主动心跳保活**。
- **`BinaryStream` 面向字节流协议隧道**（把 WebSocket 伪装成一条标准 TCP 流去承载 HTTP 代理、SSH 或 [Mini-Gateway Lab 3 隧道](../../netstack/lab01_tunnel/README.md)）：它满足 Go 标准库的 `io.ReadWriteCloser`，你可以直接把它交给 `io.Copy`、`bufio.Reader` 甚至 `tls.Client`！

---

## 六、接口契约、设计缘由与思考脚手架（无伪代码剧透）

### 6.1 `Peer`（[peer.go](./peer.go)）

- **设计缘由**：将“协议状态机（Lab 3）”与“并发调度/生命周期治理（Lab 4）”解耦，使 `lab01_conn.Conn` 保持纯粹、易测，而把多协程协调、背压和心跳全部收拢在 `Peer` 中。
- **接口契约与不变量**：
  - `NewPeer(conn, cfg)`：归一化 `SendQueueSize`（`<= 0` 取 `DefaultSendQueueSize`）与 `PongTimeout`（`PingInterval > 0 && PongTimeout <= 0` 时取 `PingInterval * 2`）。
  - `Start()`：启动内部读泵、写泵与（若 `PingInterval > 0`）心跳监控；保证只启动一次（幂等）。
  - `Send(msg)`：
    - 可被任意多协程在任何时刻（包括关闭并发窗口期）安全调用，**绝不 panic**；
    - 队列未满且连接未关闭时非阻塞入队并返回 `nil`；
    - 连接已关闭时返回 `ErrPeerClosed`；
    - 队列已满时**立即非阻塞返回 `ErrSlowConsumer`**。
  - `Close(code, reason)`：幂等触发优雅关闭，唤醒所有内部阻塞协程；所有内部协程退出后关闭 `Done()` 并最多触发一次 `OnClose(err)`。
  - `Done()` & `Err()`：`Done()` 关闭后保证所有内部协程已经退出，且此时调用 `Err()` 能稳定读到导致退出的首个根因错误（无数据竞争）。
- **思考脚手架**：
  1. **如何优雅避免 `send on closed channel` panic？** 提示：不要靠 `close(sendCh)` 来通知 `WritePump` 退出，而是引入一个独立的只读关闭信号通道 `stopCh`！思考在 `Send()` 里用 `select` 同时监听 `<-p.stopCh`、`p.sendCh <- msg` 和 `default` 时，如果 `stopCh` 已关闭且 `sendCh` 也有空位，Go 的 `select` 会随机选一个分支——你该如何保证已关闭的 `Peer` 优先返回 `ErrPeerClosed`？
  2. **心跳监控如何做到与 `ReadPump`/`WritePump` 无竞态协作？** 提示：当 `lab01_conn.Conn` 收到 `Pong` 时会触发你注册的 `SetPongHandler`（在 `ReadPump` 协程中执行），而心跳检查在另一个协程里读取“最后收到 Pong 的时间戳”——用 `atomic.Int64`（存 `UnixNano`）如何做到零锁且 100% `-race` 安全？
  3. **如果 `WritePump` 阻塞在底层 `conn.WriteMessage`（比如对端是 `net.Pipe()` 且不读了），此时主协程调用 `peer.Close(...)`**：`conn.Close(...)` 如何把卡死在 `WriteMessage` 里的 `WritePump` 瞬间解阻？

### 6.2 `BinaryStream`（[stream.go](./stream.go)）

- **设计缘由**：弥合 WebSocket 离散消息模型与标准 `io.ReadWriteCloser` 连续字节流模型之间的鸿沟，让你的 WebSocket 协议栈能够直接作为传输层承载任意字节流应用。
- **接口契约与不变量**：
  - `Write(p)`：将 `p` 作为单条 `OpBinary` 消息通过底层 `Conn.WriteMessage` 写出，成功返回 `(len(p), nil)`；空切片 `len(p) == 0` 应安全返回 `(0, nil)`。
  - `Read(p)`：
    - 若内部残留缓冲有未读字节，优先拷贝到 `p` 并推进偏移（不必等下一条消息）；
    - 若残留缓冲为空，调用底层 `Conn.ReadMessage()` 读取下一条消息：
      - 若遇到 `OpText` 消息，返回 `(0, ErrUnexpectedTextMessage)`；
      - 若遇到正常关闭（`*lab01_conn.CloseError`）或 `io.EOF`，返回 `(0, io.EOF)`；
      - 若收到空载荷 `OpBinary` 消息，应继续读取直到拿到非空数据或遇到错误/EOF（符合 `io.Reader` 不在无错时返回 `0, nil` 导致调用方误判的惯例）。
  - `Close()`：调用底层 `Conn.Close(lab01_conn.CloseNormalClosure, "")`。
- **思考脚手架**：
  - 如果底层刚刚收了一条 1 MB 的 `OpBinary` 消息，调用方分多次 `Read` 终于把最后 1 字节也读完了，此时你的残留切片 `buf = buf[n:]` 变成了 `len == 0`，但它的底层数组引用依然指向那 1 MB 内存！你该如何避免它在连接闲置期间一直阻止 GC 回收这 1 MB 内存？

---

## 七、测试分层、验收命令与并发调试手册

### 7.1 测试分层结构（[concurrency_test.go](./concurrency_test.go)）

| 测试层级 | 测试函数 | 验证的核心能力 |
| :--- | :--- | :--- |
| **Level 3：全栈并发压测** | `TestPeer_FullStackConcurrentSend100Goroutines` | 串联 **Lab 1 + Lab 2 + Lab 3 + Lab 4**，多协程并发发 500 条消息零乱码、零 `-race` 竞争、关闭后双端 `Done()` 立即收敛 |
| **Level 3：背压与慢消费者** | `TestPeer_BackpressureSlowConsumer` | 零缓冲 `net.Pipe()` 模拟停读慢客户端，验证非阻塞 `ErrSlowConsumer` 及停机后写泵立刻解阻退出 |
| **Level 3：心跳黑洞与保活** | `TestPeer_HeartbeatBlackholeAndKeepAlive` | 真实 TCP 黑洞检测（`ErrHeartbeatTimeout`）+ 健康连接跨多轮心跳周期保持存活 |
| **Level 4：字节流隧道适配** | `TestBinaryStream_ShortBufferReadAndTextRejection` | 10 KB 二进制流用 13B 极小缓冲无损读出 + 拒绝混入 `OpText` 帧 |

### 7.2 验收命令

```bash
# 运行 Lab 4 全部测试（务必开启 -race 并多次重复验证无偶发竞态）
go test -race -count=3 -v ./websocket/lab02_concurrency/...

# 运行整个 WebSocket 专题（Lab 1 ~ Lab 4）全套验收！
go test -race -v ./websocket/...
```

### 7.3 并发调试手册（Debugging Playbook）

1. **`TestPeer_BackpressureSlowConsumer` 退出时卡在 `<-peer.Done()`**：说明 `WritePump` 卡死在底层 `conn.WriteMessage`，而 `peer.Close` 试图等 `WritePump` 退出之后才关底层 `conn`——**顺序反了！** 必须先关底层 `conn` 打断阻塞 I/O，再等 `wg.Wait()`！
2. **`-race` 报告 `Peer.Err()` 或 `lastPong` 数据竞争**：检查 `Err()` 是否在加锁或 `sync.Once` 保护下写入、且确保在 `close(done)` 之前（Happens-Before 保证）完成写入；`lastPong` 应使用 `atomic.Int64`。
3. **`TestPeer_HeartbeatBlackholeAndKeepAlive` 中 `HealthyPeerStaysAlive` 误报超时**：检查 `Peer.Start()` 是否真的向底层 `lab01_conn.Conn` 调用了 `SetPongHandler(...)` 来刷新 `lastPong`！

---

## 八、工程权衡与主流生产库对照

- **每连接 2~3 个 Goroutine vs `epoll/netpoll` 事件驱动**：
  - Go 标准模型（`gorilla/websocket`、`coder/websocket` 以及本 Lab）为每条活跃连接分配 1 个读协程 + 1 个写协程，在单机 1 万 ~ 10 万并发连接下极其清晰且游刃有余（每协程初始栈仅 2 KB）。
  - 当单机并发冲向 **100 万长连接**（绝大部分处于静默闲置状态）时，百万级协程栈 + 读写缓冲会吃掉数 GB 内存；此时 `gobwas/ws` + `epoll`（仅在 socket 可读时从池中借协程处理）成为终极方案。
- **有界队列满时的三种工业背压策略**：
  1. **快速失败返回错误（本 Lab 采用）**：由上层决定是直接踢掉慢客户端还是降级丢弃非关键帧；
  2. **丢旧保新（Ring Buffer）**：适合股票行情、实时传感器等“最新状态覆盖旧状态”场景；
  3. **阻塞带超时（`SendWithContext`）**：适合不可丢包的 RPC 或文件传输场景。

---

## 九、深度思考题

1. **为什么 `Peer.Close()` 必须遵守「先标记关闭 & 关闭底层连接 → 再等待 `wg.Wait()` → 最后关闭 `Done()`」的严格顺序？** 如果把其中任意两步调换，分别会触发什么死锁或竞态？
2. **结合 [Mini-Gateway Lab 3](../../netstack/lab01_tunnel/README.md) 思考**：现在你手里已经有了 `BinaryStream`（一个标准 `io.ReadWriteCloser`），如果要把你的 Mini-Gateway 代理隧道套在 `wss://` 之上穿过 Cloudflare CDN，你只需要改动哪一层？套上 WebSocket 后，在丢包率 5% 的跨洋链路上可能会遇到什么“TCP-over-TCP”副作用？
3. **心跳风暴（Thundering Herd）问题**：假设你的网关在重启后瞬间重连了 50,000 个客户端，每个 `Peer` 都设了 `PingInterval = 30s`。30 秒后所有 50,000 个定时器在同一毫秒同时醒来发 Ping，会导致什么现象？该如何用极简的代码（提示：Jitter 抖动）彻底消除这种尖刺？
