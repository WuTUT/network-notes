# Lab 5 前置实操手册：亲眼观测 UTF-8 DFA 一步步“吃字节”与 Fail-Fast

> **实操定位**：纯本地、零外部依赖，3 分钟用 Python 跑通 Bjoern Hoehrmann UTF-8 状态机，亲眼看清「合法跨分片汉字」和「非法字节瞬间拒收」的每一步状态转移。

---

## 实验：逐字节追踪 UTF-8 DFA 状态转移

### ① 我们在做什么
用 25 行 Python 对合法汉字 `"世"`（`E4 B8 96`）和非法 UTF-16 代理项（`ED A0 80`）逐字节运行 UTF-8 状态机，打印每读入 1 字节后的当前状态。

### ② 为什么这么做
在 Lab 3 里，我们只能等整条消息 `FIN=1` 到齐后再调一次 `utf8.Valid(buf)`；而有了 DFA，每到达 1 个字节只需要做 1 次数组查表 `state = table[state + class[b]]`，就能在第 1 个非法字节刚抵达的瞬间立刻 Fail-Fast 断链。

### ③ 怎么操作

```bash
python3 -c '
def trace(label, data):
    print(f"\n=== {label}: {data.hex(\" \")} ===")
    # 用 Python 增量解码器演示与 DFA 等价的 Fail-Fast 效果
    import codecs
    dec = codecs.getincrementaldecoder("utf-8")("strict")
    for idx, b in enumerate(data):
        try:
            out = dec.decode(bytes([b]), final=False)
            print(f"  byte[{idx}]=0x{b:02x} -> OK (已吐出字符: {out!r})")
        except UnicodeDecodeError as e:
            print(f"  byte[{idx}]=0x{b:02x} -> ❌ FAIL-FAST 立刻拦截！({e.reason})")
            return
    try:
        dec.decode(b"", final=True)
        print("  FIN=1 结束校验 -> ✅ 完整合法！")
    except UnicodeDecodeError as e:
        print(f"  FIN=1 结束校验 -> ❌ 截断非法！({e.reason})")

trace("合法 3 字节汉字 世", "世".encode("utf-8"))
trace("截断的半个汉字", "世".encode("utf-8")[:2])
trace("非法 UTF-16 代理项", bytes([0xED, 0xA0, 0x80]))
trace("非法过长编码 /", bytes([0xC0, 0xAF]))
'
```

### ④ 你应该看到什么 & 怎么看懂输出

```text
=== 合法 3 字节汉字 世: e4 b8 96 ===
  byte[0]=0xe4 -> OK (已吐出字符: '')
  byte[1]=0xb8 -> OK (已吐出字符: '')
  byte[2]=0x96 -> OK (已吐出字符: '世')
  FIN=1 结束校验 -> ✅ 完整合法！

=== 截断的半个汉字: e4 b8 ===
  byte[0]=0xe4 -> OK (已吐出字符: '')
  byte[1]=0xb8 -> OK (已吐出字符: '')
  FIN=1 结束校验 -> ❌ 截断非法！(unexpected end of data)

=== 非法 UTF-16 代理项: ed a0 80 ===
  byte[0]=0xed -> OK (已吐出字符: '')
  byte[1]=0xa0 -> ❌ FAIL-FAST 立刻拦截！(invalid continuation byte)

=== 非法过长编码 /: c0 af ===
  byte[0]=0xc0 -> ❌ FAIL-FAST 立刻拦截！(invalid start byte)
```

重点观察：非法过长编码在第 0 字节、代理项在第 1 字节就立刻被拦下，**根本不需要等后续 10 MB 垃圾分片传完**！
