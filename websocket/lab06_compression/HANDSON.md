# Lab 6 前置实操手册：亲眼看见 RFC 7692 尾部 4 字节与 1000:1 解压炸弹

> **实操定位**：纯本地、零外部依赖，3 分钟用 Python 标准库 `zlib` 亲手复现 RFC 7692 §7.2.3.1 官方 `"Hello"` 压缩字节，以及仅 2 KB 就炸出 2 MB 的 Zip Bomb！

---

## 实验：验证 RFC 7692 Raw DEFLATE 尾标与 Zip Bomb

### ① 我们在做什么
用 `zlib` 的 Raw DEFLATE 模式（`wbits=-15`，不含 zlib 头与 Adler32 校验尾）压缩 `"Hello"` 与 2 MiB 全零数据，观察 `Z_SYNC_FLUSH` 产生的 `00 00 ff ff` 尾标记及压缩比。

### ② 为什么这么做
RFC 7692 最容易踩的坑是直接用了带 2 字节 zlib 头的默认压缩器，或者忘了剥离/补回 `00 00 ff ff` 导致对端解压报 `unexpected EOF`。亲手看一次原始十六进制输出就能彻底记牢。

### ③ 怎么操作

```bash
python3 -c '
import zlib

# 1. RFC 7692 §7.2.3.1 官方示例: "Hello"
co = zlib.compressobj(wbits=-15)
raw = co.compress(b"Hello") + co.flush(zlib.Z_SYNC_FLUSH)
print("含 SYNC_FLUSH 尾标的原始输出:", raw.hex(" "))
assert raw.endswith(b"\x00\x00\xff\xff")
stripped = raw[:-4]
print("剥离尾部 4B 后的线上载荷    :", stripped.hex(" "))

# 2. 解压炸弹威力演示: 2 MiB 全零
co2 = zlib.compressobj(wbits=-15)
bomb = (co2.compress(b"\x00" * (2 * 1024 * 1024)) + co2.flush(zlib.Z_SYNC_FLUSH))[:-4]
print(f"\nZip Bomb: 2 MiB 全零压缩后仅 {len(bomb)} 字节 (放大倍数 {2*1024*1024/len(bomb):.0f}x !)")
'
```

### ④ 你应该看到什么 & 怎么看懂输出

```text
含 SYNC_FLUSH 尾标的原始输出: f2 48 cd c9 c9 07 00 00 00 ff ff
剥离尾部 4B 后的线上载荷    : f2 48 cd c9 c9 07 00

Zip Bomb: 2 MiB 全零压缩后仅 2046 字节 (放大倍数 1025x !)
```

重点观察：
1. `f2 48 cd c9 c9 07 00` 与 RFC 7692 §7.2.3.1 官方向量逐字节一致！
2. 仅仅 2 KB 的合法压缩帧，解压后就能膨胀 1000+ 倍——如果服务端只限帧长（`MaxFrameSize = 64 KB`）而不限解压后大小（`MaxDecompressedSize`），攻击者发一帧 64 KB 就能瞬间炸出 **64 MB** 内存！
