# Lab 3 前置实操手册：亲眼观测「跨分片 UTF-8」与「控制帧插队」

> **实操定位**：纯本地、零外部依赖，5 分钟用 Python 短脚本亲手观察为什么按单帧校验 UTF-8 会把合法的中文消息误杀，以及 Close 状态码 1005/1006 的真实线格式含义。

---

## 实验 1：为什么绝不能对每个分片单独调用 `utf8.Valid(frame.Payload)`？

### ① 我们在做什么
把中文字符串 `"世界"` 编码为 UTF-8 字节后，在任意字节位置切分成 3 个 WebSocket 分片，分别检查单个分片与重组后的 UTF-8 合法性。

### ② 为什么这么做
这是 WebSocket 实现者在 **Autobahn 6.x** 测试集上挂得最惨的经典 Bug：RFC 6455 §5.4 明确允许发送方在**任意字节边界**（哪怕把一个 3 字节汉字拦腰斩断！）切分文本消息。如果接收方对每个分片单独跑 `utf8.Valid`，合法的中文/Emoji 流量就会被误判成 `1007 Invalid Payload` 断链！

### ③ 怎么操作

```bash
python3 -c '
raw = "世界".encode("utf-8")
print("完整 UTF-8 字节:", raw.hex(" "), f"(总长 {len(raw)} 字节)")

frags = [raw[:1], raw[1:2], raw[2:]]
for idx, f in enumerate(frags, 1):
    try:
        f.decode("utf-8")
        ok = True
    except UnicodeDecodeError:
        ok = False
    print(f"分片 {idx}: {f.hex(\" \"):<14s} | 单独 UTF-8 校验通过? {ok}")

reassembled = b"".join(frags)
print("重组后解码:", reassembled.decode("utf-8"), "✅ 完整消息合法！")
'
```

### ④ 你应该看到什么 & 怎么看懂输出

```text
完整 UTF-8 字节: e4 b8 96 e7 95 8c (总长 6 字节)
分片 1: e4             | 单独 UTF-8 校验通过? False
分片 2: b8             | 单独 UTF-8 校验通过? False
分片 3: 96 e7 95 8c    | 单独 UTF-8 校验通过? False
重组后解码: 世界 ✅ 完整消息合法！
```

重点观察：**3 个分片单独校验全都是 `False`**，但拼起来却是 100% 合法的 `"世界"`！

---

## 实验 2：Close 帧载荷长度 `0`、`1`、`2+N` 的三种命运

### ① 我们在做什么
打印不同载荷长度的 Close 帧，理解为什么 0 字节合法、1 字节必死、2 字节及以上必须校验状态码范围。

### ② 为什么这么做
RFC 6455 §5.5.1 规定 Close 帧的载荷要么为空（0 字节），要么前 2 字节是一个大端序 `uint16` 状态码 + 可选 UTF-8 原因。因此 1 字节的 Close 载荷处于「有状态码但少了一半」的非法状态，必须立刻判为 `1002 Protocol Error`。

### ③ 怎么操作

```bash
python3 -c '
import struct

cases = [
    ("0 字节（空载荷）", b""),
    ("1 字节（截断非法）", b"\x03"),
    ("2 字节（1000 正常关闭）", struct.pack("!H", 1000)),
    ("2+3 字节（1000 + bye）", struct.pack("!H", 1000) + b"bye"),
    ("2 字节（1005 严禁上线！）", struct.pack("!H", 1005)),
]
for desc, payload in cases:
    print(f"{desc:<26s} | len={len(payload):2d} | hex={payload.hex(\" \")}")
'
```

### ④ 你应该看到什么 & 怎么看懂输出

```text
0 字节（空载荷）               | len= 0 | hex=
1 字节（截断非法）              | len= 1 | hex=03
2 字节（1000 正常关闭）         | len= 2 | hex=03 e8
2+3 字节（1000 + bye）        | len= 5 | hex=03 e8 62 79 65
2 字节（1005 严禁上线！）       | len= 2 | hex=03 ed
```
