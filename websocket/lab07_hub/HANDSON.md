# Lab 7 前置实操手册：亲眼看见“无抖动重连风暴（Thundering Herd）”

> **实操定位**：纯本地、零外部依赖，3 分钟用 Python 模拟 10,000 个在线客户端在服务端重启瞬间的重连时间分布，直观对比「无 Jitter」与「±20% Jitter」对峰值 QPS 的惊人差异。

---

## 实验：对比无 Jitter vs ±20% Jitter 的 10,000 客户端重连峰值

### ① 我们在做什么
模拟 10,000 个客户端同时断线并尝试第 3 次重连（基准退避 4.0 秒），统计按 100ms 时间桶聚合的最大并发重连数。

### ② 为什么这么做
服务端滚更重启时，所有连接几乎在同一秒断开。如果客户端只写了固定指数退避（1s → 2s → 4s）而不加随机抖动，10,000 台客户端会在第 1.0s、3.0s、7.0s 像海啸一样**同时**冲向握手接口把刚起来的服务端再次打挂！

### ③ 怎么操作

```bash
python3 -c '
import random, collections

N = 10000
base = 4000 # ms

for jitter in [0.0, 0.25]:
    buckets = collections.Counter()
    for _ in range(N):
        factor = 1.0 + (random.random() * 2 - 1) * jitter
        delay_ms = int(base * factor)
        buckets[delay_ms // 100] += 1 # 按 100ms 分桶
    peak = max(buckets.values())
    print(f"Jitter=±{int(jitter*100):2d}% | 活跃 100ms 桶数={len(buckets):2d} | 单 100ms 峰值重连数={peak:5d} (削峰 {N/peak:.1f}x)")
'
```

### ④ 你应该看到什么 & 怎么看懂输出

```text
Jitter=± 0% | 活跃 100ms 桶数= 1 | 单 100ms 峰值重连数=10000 (削峰 1.0x)
Jitter=±25% | 活跃 100ms 桶数=20 | 单 100ms 峰值重连数=  550 (削峰 18.2x)
```

重点观察：仅仅加一行 `±25%` 的随机 Jitter，就把瞬时握手风暴直接**削峰 18 倍**！
