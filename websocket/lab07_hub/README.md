# Lab 7：多房间广播网关（`Hub`）、优雅停服与抗惊群重连

> **动手写代码前建议先做 3 分钟实操**：阅读 [Lab 7 前置实操手册](./HANDSON.md)，用 15 行 Python 亲眼看看 10,000 个客户端同时断线重连时，加不加随机抖动（Jitter）峰值相差 18 倍。  
> **与前序 Lab 的衔接**：[Lab 4](../lab04_concurrency/README.md) 已经把**单条连接**做成了并发安全的 `*Peer`（自带读写协程、有界发送队列、心跳和 `ErrSlowConsumer` 背压保护）。本 Lab 往前迈一步：在服务端把成千上万条 `*Peer` 组织成一个**多房间广播网关（`Hub`）**，并在客户端配套一个**带随机抖动的重连退避器（`Backoff`）**。

---

## 目录

1. [一、为什么需要 `Hub`？先写一个最朴素的版本，再看它怎么翻车](#一为什么需要-hub先写一个最朴素的版本再看它怎么翻车)
2. [二、全景图与术语 / 配置速查表（阅读零突兀）](#二全景图与术语--配置速查表阅读零突兀)
3. [三、状态级端到端追踪：三张表在 Register → Join → Broadcast → Evict → Leave → Drain 中如何一步步变化](#三状态级端到端追踪三张表在-register--join--broadcast--evict--leave--drain-中如何一步步变化)
4. [四、并发红线：为什么不能拿着锁调 `peer.Close()`？](#四并发红线为什么不能拿着锁调-peerclose)
5. [五、文件地图与 `protocol.go` 已提供代码的设计缘由](#五文件地图与-protocolgo-已提供代码的设计缘由)
6. [六、接口契约、`Backoff` 数值算例与思考脚手架](#六接口契约backoff-数值算例与思考脚手架)
7. [七、测试分层与验收命令](#七测试分层与验收命令)
8. [八、工程权衡与真实开源库对照](#八工程权衡与真实开源库对照)
9. [九、深度思考题](#九深度思考题)

---

## 一、为什么需要 `Hub`？先写一个最朴素的版本，再看它怎么翻车

到 Lab 4 为止，我们只有**单条连接**（一个 `*lab04_concurrency.Peer`）。但在真实的线上业务里，服务端几乎不会只服务 1 个人：

- **聊天室 / 协同文档**（Socket.IO、Centrifugo、`gorilla/websocket` 官方 `chat` 示例）：把用户按频道 / 文档 ID 分组，一条消息发给同组所有人；
- **音视频 RTC**（LiveKit、Agora）：把参会者按 `Room` 分组，房间内事件只推给同房成员；
- **游戏服务器**（Colyseus、Photon）：把玩家按对局 `Room` / 地图场景分组，同步房间内状态；
- **实时行情推送**：订阅了 `"quotes"` 主题的客户端一起收行情，没订阅的不收。

无论叫 `Hub`、`Room`、`Channel` 还是 `Topic`，底层抽象几乎一模一样：**服务端需要一个“总管”来同时管理几千上万条 `*Peer`，并支持按房间群发消息。**

### 1.1 最朴素的起点长什么样？

如果让你自己从零写这个“总管”（我们叫它 `Hub`），你大概率会先写出下面这个最简单的结构体：

```text
Hub {
    mu      sync.RWMutex                 // 保护下面两张表不被多个协程同时改坏
    clients map[string]*Peer             // 花名册：clientID -> 对应的 Peer
    rooms   map[string]map[string]*Peer  // 房间表：room名 -> 这个房间里有哪些 Peer
}
```

然后为了让**掉线的用户自动从名单里消失**（不用业务代码到处手动删），你在把新连接注册进 `Hub` 时，会顺手给 Lab 4 的 `PeerConfig` 挂一个退出回调 **`OnClose`**（当该 `Peer` 因断线或关闭彻底结束时，会自动调用这个钩子）：

```text
OnClose: func(err error) {
    hub.Unregister(clientID) // 这条连接一关，自动回来删名单
}
```

### 1.2 把这个朴素版本放到并发线上，立刻会撞上 4 个真坑

前因就这么简单。但只要把它丢进多协程环境里跑起来，马上会顺藤摸瓜暴露出 4 个单连接阶段完全看不到的问题——**本 Lab 就是为了把这 4 件事逐一解决**：

1. **拿着锁去关连接，自己把自己锁死（回调重入死锁）**  
   如果你为了“线程安全”，在 `mu.Lock()` 还没松开的时候，直接调用了 `peer.Close()`；而 `peer.Close()` 触发了上面挂的 `OnClose` 回调，回调又跑去调用 `hub.Unregister()` 想拿**同一把 `mu.Lock()`**——  
   结果：你拿着钥匙站在门里，自己等自己开门，整个服务瞬间卡死。
2. **卡住的慢连接赖在房间里不走**  
   向房间广播时，某个用户网络断了或客户端卡死不读数据。Lab 4 的 `Peer.Send()` 只会返回 `ErrSlowConsumer` 表示“队列满了发不进去”。如果 `Hub` 不顺手把它踢出房间并关掉，它就会一直占着在线名额和内存，之后每次广播还得白白再试它一遍。
3. **人都退光了，空房间没删（内存泄漏）**  
   临时聊天室、游戏对局房不断创建又解散。如果 `Leave` 删掉房间最后一个人时忘了 `delete(h.rooms, room)`，几天后 `rooms` 里就会堆积几百万个空 `map` 把内存吃光。
4. **发版重启时“一刀切” + 1 万个客户端齐刷刷重连打挂新服务**  
   直接 `kill -9` 重启，所有连接异常断开（客户端收到混乱的 **`1006 Abnormal Closure`**——表示底层 TCP 突然断了、没收到规范的 Close 帧），接着大家按固定间隔（比如都是 1 秒后）在同一毫秒全部冲回来重连，把刚启起来的新进程直接撞趴。  
   正确做法是双端配合：
   - **服务端**：停服前先拒新连接，再给所有存量连接礼貌发送 **`Close(1001 Going Away)`**（“我要重启了”）并等它们干净退出（**Graceful Drain**）；
   - **客户端**：重连等待时间按指数拉长，并叠加一点**随机抖动（Jitter）**，把同时冲回来的峰值打散。

---

## 二、全景图与术语 / 配置速查表（阅读零突兀）

### 2.1 双端配合全景图

> **形象类比：电视台演播厅调度台 + 观众有序重新入场**
> - **服务端 `Hub`（调度台）** 维护三本账：
>   1. **花名册 `clients`**：`clientID → *Peer`（全服有哪些人在线）；
>   2. **频道表 `rooms`**：`room → map[clientID]*Peer`（每个房间里有哪些人，广播时直接查它）；
>   3. **反向登记表 `clientRooms`**：`clientID → map[room]struct{}`（某人加入了哪些房间——等他掉线 `Unregister` 时，**直接查这张表就知道要从哪几个房间删他**，不用傻傻遍历全服 10 万个房间！）。
> - **群发（`Broadcast`）或停服（`Drain`）时**：先持锁把要通知的人抄到一张临时名单（切片快照）上，**立刻松锁**，再到锁外逐一发消息或关连接。
> - **客户端 `Backoff`（重连节拍器）**：收到 `1001` 或断线后，按“指数拉长 + 随机抖动”的节奏错峰重连。

```text
                    【服务端：Hub】                                  【客户端：Backoff】
 ┌────────────────────────────────────────────────┐
 │  mu sync.RWMutex                               │
 │  draining    bool                              │
 │  clients     map[id]*Peer          (花名册)     │
 │  rooms       map[room]map[id]*Peer (房间 -> 人) │
 │  clientRooms map[id]map[room]struct{} (人 -> 房)│
 └──────────────┬────────────────────────┬────────┘
                │                        │
   Broadcast(room, msg)             Drain(ctx)
   1. RLock 拍成员快照，立刻 RUnlock  1. Lock 置 draining=true，拍全量快照，立刻 Unlock
   2. 锁外逐一 peer.Send(msg)         2. 锁外批量发 Close(1001 Going Away)
   3. 遇 ErrSlowConsumer:             3. 等待所有 <-peer.Done()（或 ctx 超时）
      计数+1 & 锁外摘除并 Close                   │
                │                                 ▼
                ▼                         客户端收到 1001 断线
     [Peer A] [Peer B] [Peer SLOW(被踢)]   → Backoff.Next() 计算带随机抖动的等待时长
                                           → 错峰重连新节点 → 成功后 Backoff.Reset()
```

### 2.2 核心术语速查表

| 术语 | 英文 / 协议出处 | 一句话大白话解释 |
| :--- | :--- | :--- |
| **`Hub`** | 社区惯用名（`gorilla/websocket`） | 服务端多连接总管，负责登记连接、维护房间关系、广播与停服。 |
| **扇出（Fan-out）** | 并发架构术语 | 一条消息同时复制投递给房间里 N 条连接的过程（1 变 N）。 |
| **反向索引** | `clientRooms` | 已知 `clientID` 反查他加入了哪些房间，让 `Unregister` 复杂度从 O(全服房间数) 降到 O(该用户加入的房间数)。 |
| **快照 + 锁外 I/O** | Unlock Before I/O | 持锁期间只做纯内存读写和切片拷贝，绝不调 `Send()` / `Close()` 等外部方法；松锁后再操作 `Peer`。 |
| **优雅排空** | Graceful Drain | 停服时“先拒新连接 → 给老连接发 `1001` → 等协程全部退出”的收尾流程。 |
| **`Close 1001`** | RFC 6455 `CloseGoingAway` | WebSocket 标准关闭码，含义是“服务端正在重启/下线，请择机重连”。 |
| **`Close 1006`** | RFC 6455 `CloseAbnormalClosure` | 本地合成状态码，表示底层 TCP 异常断连、没收到规范的 Close 帧（如进程被 `kill -9`）。 |
| **`peer.Done()`** | Lab 4 `Peer` 退出信号 | 只读通道 `<-chan struct{}`；当且仅当该 `Peer` 内部所有读写/心跳协程全部退出并执行完 `OnClose` 后才关闭。 |
| **惊群风暴** | Thundering Herd | 大量客户端在同一时刻同时重连，瞬间击穿刚重启的网关。 |
| **指数退避 + 抖动** | Exponential Backoff + Jitter | 重连间隔按 100ms → 200ms → 400ms 拉长，再乘以随机扰动（如 0.8~1.2）把同步尖峰打散。 |

---

## 三、状态级端到端追踪：三张表在 `Register → Join → Broadcast → Evict → Leave → Drain` 中如何一步步变化

下面用 `hub_test.go` 里的真实场景，一步一步盯着 `Hub` 内部 **5 个状态字段**（`clients`、`rooms`、`clientRooms`、`evictedSlow`、`draining`）怎么变化：

### 步骤 1：注册 3 个客户端（`SendQueueSize = 4`）
调用 `Register("A", srvA)`、`Register("B", srvB)`、`Register("SLOW", srvSlow)`（其中 `SLOW` 的对端故意不读数据）：

```text
draining    = false
evictedSlow = 0
clients     = { "A": peerA, "B": peerB, "SLOW": peerSlow }
rooms       = {}
clientRooms = {}
```

### 步骤 2：全部加入房间 `"quotes"`
依次调用 `Join("A", "quotes")`、`Join("B", "quotes")`、`Join("SLOW", "quotes")`：

```text
clients     = { "A": peerA, "B": peerB, "SLOW": peerSlow }
rooms       = { "quotes": { "A": peerA, "B": peerB, "SLOW": peerSlow } }
clientRooms = { "A": {"quotes"}, "B": {"quotes"}, "SLOW": {"quotes"} }
```
此时 `Stats()` 返回：`Clients=3, Rooms=1, EvictedSlow=0`。

### 步骤 3：连续广播 20 条消息，中途触发慢消费者摘除
每次调用 `Broadcast("quotes", msg)`：
1. **持读锁 `h.mu.RLock()`**：把 `rooms["quotes"]` 里的成员抄成临时切片 `targets = [{id:"A", peerA}, {id:"B", peerB}, {id:"SLOW", peerSlow}]`，**立刻 `h.mu.RUnlock()`**。
2. **在锁外遍历 `targets`**：
   - `peerA.Send(msg)` → 队列畅通，返回 `nil`（`sent++`）；
   - `peerB.Send(msg)` → 队列畅通，返回 `nil`（`sent++`）；
   - `peerSlow.Send(msg)`：虽然队列容量是 `4`，但 `peerSlow` 内部的写协程（`writePump`）会立刻从队列里取走第 1 条消息并卡死在底层 `Write()` 上（因为对端 `cliSlow` 故意不读），接着第 2~5 条才真正填满长度为 `4` 的队列缓冲；所以到了第 5~6 条时队列已满，`Send()` 立刻返回 **`lab04_concurrency.ErrSlowConsumer`**（绝不阻塞！）。
3. **锁外摘除 `SLOW`**：
   - 先立刻从 `clients`、`rooms["quotes"]`、`clientRooms` 中把 `"SLOW"` 摘除（不等 `OnClose` 异步触发，这样下一轮 `Broadcast` 立刻就不会再尝试发给它），且只有真正删掉该 `peerSlow` 的那一次才把 `evictedSlow` 加 1，避免并发广播重复计数；
   - 再在**锁外**调用 `peerSlow.Close(lab03_conn.CloseGoingAway, "slow consumer")`。随后 `Close` 触发的 `OnClose -> Unregister("SLOW")` 因为幂等性（查无此人或指针不匹配直接返回）完全安全，不会报错也不会重复计数。

摘除后，三张表变成：

```text
evictedSlow = 1
clients     = { "A": peerA, "B": peerB }
rooms       = { "quotes": { "A": peerA, "B": peerB } }
clientRooms = { "A": {"quotes"}, "B": {"quotes"} }
```
后续第 7~20 条广播时，`"SLOW"` 已经不在 `rooms["quotes"]` 里了，完全不会再打扰健康成员 A 和 B。

### 步骤 4：A 和 B 退出房间，空房间被清理
1. `Leave("A", "quotes")`：`rooms["quotes"]` 还剩 `"B"`，不删房间键；`clientRooms["A"]` 变空，删除 `"A"` 键。
2. `Leave("B", "quotes")`：`rooms["quotes"]` 长度变为 `0` → **必须 `delete(h.rooms, "quotes")`**！

```text
clients     = { "A": peerA, "B": peerB }
rooms       = {}             <-- 空房间已彻底删除，Stats().Rooms == 0！
clientRooms = {}
```

### 步骤 5：发版停服 `Drain(ctx)`
1. **持写锁 `h.mu.Lock()`**：
   - 置 `h.draining = true`（此后任何并发来的 `Register("latecomer", ...)` 都会立刻看到 `draining == true` 并返回 `ErrHubDraining`）；
   - 把当前所有在线 `clients` 抄进临时切片 `peers = [peerA, peerB]`；
   - **立刻 `h.mu.Unlock()`**。
2. **在锁外逐一关闭**：对 `peerA`、`peerB` 调用 `peer.Close(lab03_conn.CloseGoingAway, "server shutting down")`，对端收到 **`1001`** 关闭码。
3. **等待退出**：依次等待 `<-peer.Done()`（确认每个 Peer 的读写/心跳协程与 `OnClose` 都已收尾），同时监听 `<-ctx.Done()`（超时则返回 `ctx.Err()`）。全部退出后，`OnClose` 已把 `clients` 清空，最终状态为：

```text
draining    = true
clients     = {}
rooms       = {}
clientRooms = {}
```

`Drain` 返回 `nil`。

---

## 四、并发红线：为什么不能拿着锁调 `peer.Close()`？

把“错误写法”和“正确写法”并排摆出来，一眼就能看透：

```text
【错误写法：持锁调 Close / 等 Done → 死锁】
  Drain() 拿到 h.mu.Lock()
    ├─ 调用 peer.Close(1001, ...)
    │    └─ 触发 OnClose 回调 → 回调调用 h.Unregister(id) → 试图拿 h.mu.Lock()
    └─ 等待 <-peer.Done()       <-- doneCh 要等 OnClose 返回才会关闭！
                                    结果：Drain 等 OnClose，OnClose 等 Drain 放锁 → 100% 死锁！

【正确写法：先快照、立刻松锁、锁外再 Close 和等 Done】
  Drain() 拿到 h.mu.Lock()
    ├─ h.draining = true
    ├─ peers = 拷贝当前所有 *Peer
    └─ h.mu.Unlock()                      <-- 锁已经释放！
  for _, p := range peers {
      p.Close(1001, ...)                  <-- 此时 OnClose 再去拿 h.mu.Lock() 完全畅通！
  }
  for _, p := range peers {
      <-p.Done()
  }
```

> **为什么同步和异步 `OnClose` 都会踩坑？**  
> 如果 `OnClose` 是同步执行的，持锁调 `peer.Close()` 当场就死锁；即便像 Lab 4 的 `Peer` 那样把 `OnClose` 放在独立协程里并在结束后才关闭 `doneCh`，只要你在持锁期间等待 `<-peer.Done()`，依然形成“Drain 持锁等 `doneCh` → `doneCh` 等 `OnClose` → `OnClose` 等锁”的 100% 死锁闭环。因此铁律只有一条：**持锁期间只做纯内存操作，绝不调用外部对象方法或等待其退出。**

除了这条最致命的锁红线，还有 **3 条并发不变量** 必须守住：

| 不变量 | 踩坑场景 | 正确做法 |
| :--- | :--- | :--- |
| **1. `Register` 与 `Drain` 共享同一把锁** | `Drain` 刚拍完快照、还没来得及置 `draining=true`，并发 `Register` 溜进来一条新连接，结果漏关了 | 在同一把 `h.mu.Lock()` 里检查/设置 `h.draining` 和操作 `h.clients` |
| **2. 防止旧 `OnClose` 误删新重连的同名客户端** | 客户端 `"A"` 断线后立刻用 `"A"` 重连注册了 `peerA_new`，此时旧连接 `peerA_old` 的 `OnClose` 延迟触发了 `Unregister("A")` | 注销内部辅助方法接收 `(id, expectedPeer)`，删除前核对 `h.clients[id] == expectedPeer` |
| **3. 同一 `clientID` 重复注册拒绝** | `"A"` 已经在线，又调用 `Register("A", ...)`，直接覆盖会导致旧 `Peer` 变成无人管理的协程孤儿 | 若 `h.clients[clientID]` 已存在，直接返回 `ErrDuplicateClient` |

---

## 五、文件地图与 `protocol.go` 已提供代码的设计缘由

### 5.1 文件地图

| 文件 | 状态 | 职责说明 |
| :--- | :--- | :--- |
| [protocol.go](./protocol.go) | **已提供** | 定义 `HubConfig`、`HubStats`、`ReconnectConfig`、默认常量与 5 个哨兵错误 |
| [hub.go](./hub.go) | **待你实现** | 仅含最小可编译空壳，实现 `Hub` 的注册、房间管理、广播摘除与优雅停服 |
| [backoff.go](./backoff.go) | **待你实现** | 仅含最小可编译空壳，实现指数退避 + Jitter 计算器 |
| [hub_test.go](./hub_test.go) | **已提供** | 覆盖多房间广播、慢消费者自动摘除、空房间清理、`Drain(1001)` 与 `Backoff` 数值边界 |
| [HANDSON.md](./HANDSON.md) | **已提供** | 零外部依赖 Python 实操，直观观测无 Jitter vs ±25% Jitter 的峰值差异 |

### 5.2 `protocol.go` 字段速查表（每个字段怎么用）

**`HubConfig`（传给 `NewHub`）**：

| 字段 | 默认值 | 为什么需要它 / 怎么传给 Lab 4 `Peer` |
| :--- | :--- | :--- |
| `MaxClients` | `<= 0` 时用 `DefaultMaxClients`（`10000`） | 限制单机最大在线连接数，防止无限接入导致 OOM；超限时 `Register` 返回 `ErrMaxClientsReached` |
| `SendQueueSize` | `<= 0` 时用 `DefaultSendQueueSize`（`32`） | 透传给 `lab04_concurrency.PeerConfig.SendQueueSize`，控制单条连接的发送缓冲上限（测试中设为 `4` 以快速触发慢消费者） |
| `PingInterval` | `0`（不启用） | 透传给 `PeerConfig.PingInterval`，控制心跳间隔 |
| `PongTimeout` | `0`（不启用） | 透传给 `PeerConfig.PongTimeout`，控制心跳超时 |

> **怎么把 `conn` 变成 `*Peer`？**  
> 在 `Register(clientID, conn)` 中调用 `lab04_concurrency.NewPeer(conn, lab04_concurrency.PeerConfig{ SendQueueSize: ..., PingInterval: ..., PongTimeout: ..., OnClose: ... })`，再调用 `peer.Start()` 启动它的读写协程。

**`HubStats`（`Stats()` 返回值）**：

| 字段 | 含义 |
| :--- | :--- |
| `Clients` | 当前在线客户端数量（`len(h.clients)`） |
| `Rooms` | 当前**非空**房间数量（`len(h.rooms)`，空房间必须已删除） |
| `EvictedSlow` | 累计因 `ErrSlowConsumer` 被自动摘除的慢消费者次数（`int64`，可用 `atomic.Int64` 或在锁内递增） |

**5 个哨兵错误**：

| 错误 | 何时返回 |
| :--- | :--- |
| `ErrHubDraining` | `Drain()` 已调用后，再调用 `Register()` |
| `ErrMaxClientsReached` | 在线数已达到 `MaxClients`，再调用 `Register()` |
| `ErrDuplicateClient` | `clientID` 已存在，再调用 `Register()` |
| `ErrClientNotFound` | `Join(clientID, room)` 时 `clientID` 未注册 |
| `ErrNotImplemented` | 空壳默认占位错误，实现完成后不再返回 |

---

## 六、接口契约、`Backoff` 数值算例与思考脚手架

### 6.1 `Hub`（[hub.go](./hub.go)）

```go
func NewHub(cfg HubConfig) *Hub
func (h *Hub) Register(clientID string, conn *lab03_conn.Conn) (*lab04_concurrency.Peer, error)
func (h *Hub) Unregister(clientID string)
func (h *Hub) Join(clientID, room string) error
func (h *Hub) Leave(clientID, room string)
func (h *Hub) Broadcast(room string, msg lab04_concurrency.Message) int
func (h *Hub) Drain(ctx context.Context) error
func (h *Hub) Stats() HubStats
```

- **接口契约**：
  - `NewHub(cfg)`：填充 `MaxClients` / `SendQueueSize` 默认值，初始化内部 map。
  - `Register(clientID, conn)`：
    - 依次检查：`draining` → `ErrHubDraining`；已存在 → `ErrDuplicateClient`；达到 `MaxClients` → `ErrMaxClientsReached`。
    - 把 `conn`（`*lab03_conn.Conn`）包装并启动为 `*lab04_concurrency.Peer`，挂上 `OnClose` 回调确保 Peer 退出时自动注销自身，返回 `(peer, nil)`。
  - `Unregister(clientID)`：线程安全、幂等、无返回值；从 `clients` 删掉自己，并通过反向表 `clientRooms` 把自己从所有加入过的房间移出（顺手删除变空的房间）。
  - `Join(clientID, room)`：若 `clientID` 未注册返回 `ErrClientNotFound`；否则同时写入 `rooms[room][clientID]` 和 `clientRooms[clientID][room]`（重复加入同一房间应幂等）。
  - `Leave(clientID, room)`：线程安全、幂等、无返回值；从房间移除该成员，若房间变空必须 `delete(h.rooms, room)`。
  - `Broadcast(room, msg)`：
    - 持读锁快照房间成员后立刻松锁；
    - 锁外逐一调用 `peer.Send(msg)`，成功则计数 `sent++`；
    - 若返回 `errors.Is(err, lab04_concurrency.ErrSlowConsumer)`，触发慢消费者摘除（注销 + `EvictedSlow++` + 锁外 `peer.Close(lab03_conn.CloseGoingAway, "slow consumer")`）；
    - 返回成功入队的客户端数量 `sent`（`int`）。
  - `Drain(ctx)`：幂等置 `draining=true`，快照全部在线 Peer 后松锁，批量调用 `peer.Close(lab03_conn.CloseGoingAway, "server shutting down")`，等待所有 `<-peer.Done()` 或 `<-ctx.Done()`（若超时返回 `ctx.Err()`）。
  - `Stats()`：返回当前 `HubStats`。
- **思考脚手架**：
  1. 如果 2 个并发 `Broadcast` 同时对同一个慢连接 `SLOW` 拿到了 `ErrSlowConsumer`，怎么保证 `EvictedSlow` 只加 1 次，而不是加 2 次？（提示：在加锁注销 `SLOW` 时返回 `removed bool`，只有 `removed == true` 才递增 `EvictedSlow` 并调 `Close`！）
  2. 如果在 `Register` 里把 `NewPeer` / `peer.Start()` 放在持有 `h.mu.Lock()` 期间，有没有风险？如果连接刚一 `Start()` 就因为对端断开瞬间触发 `OnClose`，会不会撞上 `h.mu`？（提示：先校验并占位，或让 `OnClose` 在独立协程 / 锁外 `Start()` 后触发！）

### 6.2 `Backoff`（[backoff.go](./backoff.go)）

```go
func NewBackoff(cfg ReconnectConfig, rng func() float64) *Backoff
func (b *Backoff) Next() (time.Duration, bool)
func (b *Backoff) Reset()
```

#### 参数符号速查表

| 符号 / 字段 | 类型 | 含义与默认边界 |
| :--- | :--- | :--- |
| `BaseDelay` | `time.Duration` | 第 0 次重连的基础等待时间（如 `100ms`；若 `<= 0` 按 `0` 处理） |
| `MaxDelay` | `time.Duration` | 等待时间封顶值（如 `500ms`；仅当 `> 0` 时封顶，`<= 0` 表示不封顶） |
| `Multiplier` | `float64` | 每次失败后的放大倍数（`<= 1` 时默认 `2.0`） |
| `JitterRatio` | `float64` | 随机抖动幅度，合法范围 `[0, 1]`（例如 `0.2` 表示 `±20%`；若 `< 0` 钳位为 `0`，`> 1` 钳位为 `1`） |
| `MaxAttempts` | `int` | 最大尝试次数（`<= 0` 表示不限次数；达到上限后 `Next()` 返回 `(0, false)`） |
| `k` | `int` | 当前第几次尝试（从 `0` 开始，每次 `Next()` 成功后递增，`Reset()` 归零） |
| `rng` | `func() float64` | 注入的随机数函数，返回值范围 `[0.0, 1.0)`；传 `nil` 时默认用 `math/rand/v2.Float64` |

#### 计算公式与具体数字代入

1. **检查次数上限**：若 `MaxAttempts > 0 && k >= MaxAttempts`，返回 `(0, false)`。
2. **算第 k 次基准延迟（含封顶与防溢出）**：
   $$\text{raw}_k = \text{BaseDelay} \times \text{Multiplier}^k$$
   - 仅当 `MaxDelay > 0` 时才取封顶 $\text{base}_k = \min(\text{raw}_k,\ \text{MaxDelay})$；`MaxDelay <= 0` 时不封顶。
   - **防溢出提醒**：当 `MaxAttempts <= 0`（无限重试）且 `k` 很大时，`Multiplier^k` 可能溢出 `int64`（`time.Duration`）甚至变成 `+Inf`。应在 `float64` 阶段就先与 `float64(MaxDelay)` 或 `math.MaxInt64` 比较并提前截断，切勿先强转 `time.Duration` 再比大小。
3. **叠加随机抖动**（当 `JitterRatio > 0` 时）：
   - 先把 `rng() ∈ [0, 1)` 映射到对称区间 `[-1, +1)`：`offset = rng()*2 - 1`
   - 抖动系数：`factor = 1 + offset * JitterRatio`
   - 最终延迟：`delay = time.Duration(float64(base_k) * factor)`（若 `< 0` 则截断为 `0`；先封顶再加抖动，允许最终值在 `MaxDelay ± JitterRatio` 附近小幅浮动）。

**手算算例 1（无抖动：`BaseDelay=100ms, MaxDelay=500ms, Multiplier=2.0, JitterRatio=0, MaxAttempts=4`）**：

| 调用次数 | `k` | `100ms × 2^k` | 经 `MaxDelay=500ms` 封顶 | `Next()` 返回值 |
| :--- | :---: | :---: | :---: | :--- |
| 第 1 次 | `0` | `100ms` | `100ms` | `(100ms, true)` |
| 第 2 次 | `1` | `200ms` | `200ms` | `(200ms, true)` |
| 第 3 次 | `2` | `400ms` | `400ms` | `(400ms, true)` |
| 第 4 次 | `3` | `800ms` | **`500ms`**（封顶） | `(500ms, true)` |
| 第 5 次 | `4` | — | 已达 `MaxAttempts=4` | **`(0, false)`** |
| 调用 `Reset()` 后 | `0` | `100ms` | `100ms` | `(100ms, true)` |

**手算算例 2（带 `±20%` 抖动：`BaseDelay=100ms, JitterRatio=0.2, k=0`）**：

| 注入的 `rng()` | `offset = rng*2 - 1` | `factor = 1 + offset × 0.2` | 最终 `delay` |
| :---: | :---: | :---: | :---: |
| `0.0` | `-1.0` | `0.80` | **`80ms`** |
| `0.5` | `0.0` | `1.00` | **`100ms`** |
| `0.99` | `+0.98` | `1.196` | **`119.6ms`**（约 `120ms`） |

这样即使 10,000 个客户端同时断线，也会均匀分散在 `[80ms, 120ms]` 之间重连，而不是挤在同一个时间点。

---

## 七、测试分层与验收命令

| 测试函数 | 验证的核心能力 |
| :--- | :--- |
| `TestBackoff_ExponentialCapAndJitter` | 指数增长、`MaxDelay` 封顶、`MaxAttempts` 终止、`Reset` 与 `±20%` Jitter 区间验证（可先做这个练手！） |
| `TestHub_RoomBroadcastAndSlowConsumerEviction` | 3 客户端同房广播、A/B 零阻塞收齐 20 条、SLOW 自动摘除且 `Done()` 退出、空房间归零 |
| `TestHub_GracefulDrainClosesAllWith1001` | 5 客户端收到 `CloseGoingAway(1001)`、Drain 后新注册报 `ErrHubDraining` |

建议先跑通纯计算逻辑 `Backoff`，再攻克 `Hub`：

```bash
# 第一步：先验收 Backoff
go test -v -run TestBackoff ./websocket/lab07_hub/...

# 第二步：完整并发与竞态验收
go test -race -count=3 -v ./websocket/lab07_hub/...
```

---

## 八、工程权衡与真实开源库对照

- **单进程 `Hub` vs 分布式多节点（Redis Pub/Sub / NATS / Kafka）**：单机 Go 进程配合本 Lab 的 `Hub` 可以轻松承载 5~10 万活跃连接；当业务需要水平扩展到多台网关节点时，只需把 `Hub.Broadcast` 的入口接到 Redis Pub/Sub 或 NATS，每台节点只负责向连在自己本机的那部分订阅者做本地扇出（Centrifugo、Socket.IO Redis Adapter 都是这套架构）。
- **分片锁（Sharded Hub）**：当单机连接数超过 10 万且房间进出极其频繁时，可把 `clients` 按 `hash(clientID) % 64` 拆成 64 个分片锁降低锁竞争。
- **为什么客户端 Jitter 不能全靠外层网关限流替代**：外层 Nginx/Envoy 限流只是“安全气囊”，遇到 10 万客户端同步重连时只能返回 `429/503` 保命；如果客户端不带 Jitter，被拒的 9 万客户端下一轮还是会齐刷刷再冲一次（重试风暴），必须由客户端 SDK 配合 Jitter 把峰值真正抹平。

---

## 九、深度思考题

1. **大直播间广播优化（Prepared Message）**：假设一个 5 万人的大直播间每秒发 10 条弹幕，如果对 5 万人各自做一次 `Framer.WriteFrame`，序列化 CPU 会极其浪费。回想 [Lab 1](../lab01_framing/README.md) 的帧协议：服务端发给客户端的帧**无需掩码**（`MASK=0`），这意味着发给 5 万人的原始 WebSocket 帧字节是**完全一模一样**的——你可以怎么利用这一点设计“预编码广播帧”，把序列化开销降为 1/50000？
2. **滚动重启空窗期的消息不丢不重**：客户端收到 `Close(1001 Going Away)` 后，按 `Backoff` 重连到负载均衡器后面的另一台新版本节点。如何保证断线重连这 200ms 空窗期内房间里广播的消息不丢不重？（可回想前置实验 [RFC 6202](../prereq/rfc6202/README.md) 和 [SSE](../prereq/sse/README.md) 里的 `Seq` / `Last-Event-ID` 思路。）
