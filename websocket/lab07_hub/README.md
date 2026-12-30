# Lab 7：多房间发布-订阅广播网关、抗惊群重连与优雅停服（Hub, Backoff & Drain）

> **动手写代码前强烈建议先做 3 分钟实操**：阅读 [Lab 7 前置实操手册](./HANDSON.md)，亲眼看到 ±25% Jitter 如何把万级重连风暴瞬间削峰 18 倍。  
> **与前序 Lab 的衔接**：[Lab 4](../lab04_concurrency/README.md) 解决了单条连接的并发读写、背压与心跳；本 Lab 将成千上万条 `Peer` 组织成一个真正可上线的**多房间发布-订阅广播网关（`Hub`）**，并补齐服务端**优雅停服（Graceful Drain）**与客户端**抗惊群重连（Backoff + Jitter）**。

---

## 目录

1. [一、从单条 `Peer` 到万级连接网关：真实生产必踩的 4 个坑](#一从单条-peer-到万级连接网关真实生产必踩的-4-个坑)
2. [二、全景图与术语速查表（阅读零突兀）](#二全景图与术语速查表阅读零突兀)
3. [三、端到端追踪：一次房间广播中的慢消费者摘除与全服 Drain](#三端到端追踪一次房间广播中的慢消费者摘除与全服-drain)
4. [四、并发不变量与死锁陷阱（锁粒度与回调重入）](#四并发不变量与死锁陷阱锁粒度与回调重入)
5. [五、文件地图与已提供代码的设计缘由](#五文件地图与已提供代码的设计缘由)
6. [六、接口契约、设计缘由与思考脚手架（无伪代码剧透）](#六接口契约设计缘由与思考脚手架无伪代码剧透)
7. [七、测试分层、验收命令与调试手册](#七测试分层验收命令与调试手册)
8. [八、工程权衡与主流生产库对照](#八工程权衡与主流生产库对照)
9. [九、深度思考题](#九深度思考题)

---

## 一、从单条 `Peer` 到万级连接网关：真实生产必踩的 4 个坑

当你把 Lab 4 的 `Peer` 放到真实的聊天室、实时行情推送或协同白板里管理上万连接时，立刻会遇到四个单连接阶段看不见的系统级难题：

1. **广播锁竞争与回调重入死锁**：如果持着全局大锁 `Hub.mu` 去遍历房间调 `peer.Close()`，而 `peer.OnClose` 回调又试图反过来调用 `Hub.Unregister()` 去抢同一把 `Hub.mu`——**瞬间全服死锁！**
2. **慢消费者“赖着不走”**：`Peer.Send()` 返回了 `ErrSlowConsumer` 只是第一步；网关必须果断把它从房间摘除并关闭，否则它会一直占着在线名额和内存。
3. **空房间内存泄漏**：临时聊天室/文档协作房间不断创建和解散，如果 `Leave` 走最后一个人时不删空 `map`，几天后 `rooms` 表就会膨胀出几百万个空壳。
4. **发布重启时的“一刀切断链”与“惊群重连风暴”**：服务端发版直接 `kill -9` 会让所有客户端收到混乱的 `1006` 异常断连，随后全部客户端在同一毫秒发起重连把新进程打趴。正确做法是服务端 **Graceful Drain（批量发 `Close 1001 Going Away`）** + 客户端 **指数退避 + Jitter 抖动**。

---

## 二、全景图与术语速查表（阅读零突兀）

### 2.1 `Hub` 双向索引与无死锁扇出架构全景

> **形象类比：电视台演播厅调度台**
> - **花名册（`clients: clientID → *Peer`）** 与 **频道表（`rooms: room → set[clientID]`）** 维护清晰映射（最好再配一份反向表 `clientRooms: clientID → set[room]` 让 `Unregister` 做到 $O(\text{该用户加入的房间数})$ 而不是扫描全服所有房间！）。
> - **发通知（`Broadcast`）时**：先持读锁快速拍一张“当前房间成员快照”就**立刻松锁**，再在锁外逐一 `Send`；遇到收不动的慢观众（`ErrSlowConsumer`），锁外触发 `Unregister` + `Close`，绝不和 `OnClose` 回调撞锁！

```text
                       ┌──────────────────────────────────────┐
                       │                 Hub                  │
                       │  clients:     id -> *Peer            │
                       │  rooms:       room -> map[id]*Peer   │
                       │  clientRooms: id -> map[room]struct{}│
                       └───────┬──────────────────────┬───────┘
                               │                      │
          Broadcast(room, msg) │                      │ Drain(ctx)
       1. 持读锁快照成员列表并松锁 │                      │ 1. draining = true (拒新连接)
       2. 锁外逐一 peer.Send(msg) │                      │ 2. 快照全量 Peer 并松锁
       3. 遇 ErrSlowConsumer:    │                      │ 3. 批量 Close(1001 GoingAway)
          计数++ & 摘除关闭       │                      │ 4. 等待所有 <-peer.Done()
                               ▼                      ▼
                 [ Peer A ]  [ Peer B ]  [ Peer SLOW (被摘除) ]
```

### 2.2 本节核心术语速查表

| 术语 | 工程含义 | 一句话直觉解释 |
| :--- | :--- | :--- |
| **扇出（Fan-out）** | 一对多广播 | 一条入站事件同时复制投递给房间内 $N$ 条出站连接的过程。 |
| **锁外 I/O（Unlock Before I/O）** | 高并发防死锁铁律 | 绝不在持有全局互斥锁期间调用可能触发回调或阻塞的外部方法（如 `peer.Close()`）。 |
| **Graceful Drain（优雅排空）** | 零中断发布机制 | 收到停服信号后先摘流量（拒新连接），再礼貌通知存量连接 `1001 Going Away` 并等待全部协程安全退出。 |
| **惊群风暴（Thundering Herd）** | 同步重连灾难 | 大量客户端同时断线并在相同退避间隔后齐刷刷重连，瞬间击穿刚重启的网关。 |
| **Jitter（随机抖动）** | 削峰算法 | 在指数退避基准值上乘以随机扰动区间（如 `[0.8, 1.2]`），把同步峰值抹平为均匀流量。 |

---

## 三、端到端追踪：一次房间广播中的慢消费者摘除与全服 Drain

```text
1. 客户端 A、B、SLOW 均注册并加入房间 "quotes"（SendQueueSize = 4）
2. 业务循环连续调用 20 次 hub.Broadcast("quotes", msg):
   - 对 A、B: 队列畅通，Send() 返回 nil -> 全部收到 20 条
   - 对 SLOW: 第 5~6 次广播时队列满 -> Send() 立刻返回 ErrSlowConsumer
     -> Hub 递增 evictedSlow 计数
     -> 注销 SLOW 并调用 slowPeer.Close(CloseGoingAway, "slow consumer")
     -> 后续广播不再投递给 SLOW，slowPeer.Done() 秒级关闭！
3. 运维发版调用 hub.Drain(ctx):
   - Hub 置 draining=true -> 新来的 Register("latecomer", ...) 立刻返回 ErrHubDraining
   - 向仍在线的 A、B 发送 Close(1001, "server shutting down")
   - 等待所有 <-peer.Done() 关闭 -> Drain 返回 nil！
```

---

## 四、并发不变量与死锁陷阱（锁粒度与回调重入）

| 并发不变量 | 常见踩坑方式 |
| :--- | :--- |
| **1. 严禁持 `Hub` 锁调 `peer.Close()`** | 若 `Register` 时给 `Peer` 配了 `OnClose: func(error) { h.Unregister(id) }`，而 `Drain`/`Broadcast` 又持着 `h.mu` 调 `peer.Close()`，若 `OnClose` 同步执行就会立刻重入 `h.mu` 死锁！**永远先快照、松锁，再操作 Peer。** |
| **2. `Register` 与 `Drain` 的原子互斥** | 必须用同一把锁保护 `draining` 标志与 `clients` map：绝不允许出现 `Drain` 刚快照完现有客户端、还没来得及拦住一个并发 `Register` 导致漏关这条新连接的竞态！ |
| **3. 房间空壳必须及时 GC** | `Leave` 或 `Unregister` 删掉房间最后一个成员时，必须 `delete(h.rooms, room)`，确保 `Stats().Rooms` 归零、内存不泄漏。 |
| **4. 同一 `clientID` 重复注册保护** | 若 `clientID` 已存在，返回 `ErrDuplicateClient` 避免覆盖旧 Peer 造成协程孤儿。 |

---

## 五、文件地图与已提供代码的设计缘由

| 文件 | 状态 | 职责说明 |
| :--- | :--- | :--- |
| [protocol.go](./protocol.go) | **已提供** | 定义 `HubConfig`、`HubStats`、`ReconnectConfig` 及全部哨兵错误 |
| [hub.go](./hub.go) | **待你实现** | 仅含最小可编译空壳，由你自主设计 `Hub` 内部数据结构、锁粒度与扇出/排空逻辑 |
| [backoff.go](./backoff.go) | **待你实现** | 仅含最小可编译空壳，实现可注入随机源的指数退避 + Jitter 计算器 |
| [hub_test.go](./hub_test.go) | **已提供** | 覆盖多房间广播、慢消费者自动摘除、空房间清理、Drain 批量 `1001` 与 Backoff Jitter 验证 |
| [HANDSON.md](./HANDSON.md) | **已提供** | 零依赖前置实操手册，直观模拟 10,000 客户端惊群削峰 |

---

## 六、接口契约、设计缘由与思考脚手架（无伪代码剧透）

### 6.1 `Hub`（[hub.go](./hub.go)）

- **设计缘由**：把“连接集合管理 + 房间索引 + 背压治理 + 优雅停服”抽象为独立组件，使上层 HTTP Handler 只需在 `Upgrader.Upgrade` 成功后把连接交给 `hub.Register` 即可。
- **接口契约与不变量**：
  - `Register(clientID, conn)`：若正在 `Drain` 返回 `ErrHubDraining`；若已达 `MaxClients` 返回 `ErrMaxClientsReached`；若重复 ID 返回 `ErrDuplicateClient`；成功则创建并启动 `*lab04_concurrency.Peer`，并确保 Peer 退出时自动从 Hub 注销。
  - `Join` / `Leave` / `Unregister`：线程安全、幂等；房间最后一个成员退出时立刻删除该房间键。
  - `Broadcast(room, msg)`：向房间内所有成员扇出消息，返回成功入队数；对返回 `ErrSlowConsumer` 的成员递增 `EvictedSlow` 并触发摘除与关闭（**绝不阻塞健康成员**）。
  - `Drain(ctx)`：幂等标记停服、拒新注册、向所有当前在线 Peer 发送 `Close(lab03_conn.CloseGoingAway, ...)` 并等待全部 `<-peer.Done()` 或 `<-ctx.Done()`。
- **思考脚手架**：
  1. 在 `Broadcast` 锁外遍历快照并发现 `SLOW` 返回 `ErrSlowConsumer` 时，可能同时有 2 个并发广播协程都对 `SLOW` 拿到了 `ErrSlowConsumer`——怎么避免把同一次慢消费者摘除重复统计多次（或确保幂等注销）？
  2. 如果 `Register` 里注册的 `OnClose` 会在 `Peer` 退出时自动调用 `h.Unregister(clientID)`，而调用方同时又手动调用了 `h.Unregister(clientID)`，如何确保两个并发注销不会把“后来用同一 `clientID` 重连上来的新 Peer”给误删掉？（提示：比对 `clients[clientID] == peer`！）

### 6.2 `Backoff`（[backoff.go](./backoff.go)）

- **设计缘由**：将重连节奏控制抽为纯状态对象（与网络 I/O 解耦，且支持注入 `rng` 函数），便于确定性单测各种退避曲线与边界。
- **接口契约与不变量**：
  - 第 $k$ 次（从 0 开始）基准延迟为 $\min(\text{BaseDelay} \times \text{Multiplier}^k,\ \text{MaxDelay})$；
  - 若 `JitterRatio > 0`，在基准值基础上乘以 `1 + (rng()*2 - 1) * JitterRatio`（保证结果不为负）；
  - 若 `MaxAttempts > 0` 且已达到上限，返回 `(0, false)`；`Reset()` 归零尝试次数。

---

## 七、测试分层、验收命令与调试手册

| 测试函数 | 验证的核心能力 |
| :--- | :--- |
| `TestHub_RoomBroadcastAndSlowConsumerEviction` | 3 客户端同房广播、A/B 零阻塞收齐 20 条、SLOW 自动摘除且 `Done()` 退出、空房间归零 |
| `TestHub_GracefulDrainClosesAllWith1001` | 5 客户端收到 `CloseGoingAway(1001)`、Drain 后新注册报 `ErrHubDraining` |
| `TestBackoff_ExponentialCapAndJitter` | 指数增长、`MaxDelay` 封顶、`MaxAttempts` 终止、`Reset` 与 `±20%` Jitter 区间验证 |

```bash
go test -race -count=3 -v ./websocket/lab07_hub/...
```

---

## 八、工程权衡与主流生产库对照

- **单进程 `Hub` vs 分布式多节点（Redis Pub/Sub / NATS / Kafka）**：单机 Go 进程配合本 Lab 的 `Hub` 可以轻松承载 5~10 万活跃连接；当业务需要水平扩展到多台网关节点时，只需把 `Hub.Broadcast` 的入口接到 Redis Pub/Sub 或 NATS，每台节点只负责向连在自己本机的那部分订阅者做本地扇出！
- **分片锁（Sharded Hub）**：当单机连接数超过 10 万且房间进出极其频繁时，可把 `clients` 按 `hash(clientID) % 64` 拆成 64 个分片锁降低锁竞争。

---

## 九、深度思考题

1. **在千万级并发的聊天系统中，假设一个 5 万人的大直播间每秒发 10 条弹幕，如果我们把每条消息原样编码 5 万次（每次都要做一次 `Framer.WriteFrame`）会极大浪费 CPU。** 思考一下：服务端发给客户端的帧**没有掩码**（`MASK=0`），这意味着同一个大房间里发给 5 万人的原始 WebSocket 帧字节是**完全一模一样**的！你可以怎么利用这一点设计“预编码广播帧（Prepared Message）”来把序列化 CPU 降为 $1/50000$？
2. **如果客户端在收到 `Close(1001 Going Away)` 后，立即按 `Backoff` 重连到负载均衡器后面的另一台新版本节点，如何保证断线重连这 200ms 空窗期内房间里广播的消息不丢不重？**（回忆一下前置实验 [RFC 6202](../prereq/rfc6202/README.md) 和 [SSE](../prereq/sse/README.md) 里的 `Seq` / `Last-Event-ID` 思路！）
