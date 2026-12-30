# Lab 1 前置实操手册：亲眼看见 RFC 6455 二进制帧与掩码字节

> **实操定位**：本手册完全自包含、零外部依赖，仅需本机已有的 `python3` 或 `go`。在动手写 [framer.go](./framer.go) 之前，花 5 分钟亲手观测 TCP 拆包、三档变长编码和客户端 XOR 掩码在网线上的真实字节。

---

## 实验 1：用 20 行 Python 亲手复现 RFC 6455 §5.7 标准测试向量

### ① 我们在做什么
将字符串 `"Hello"` 分别编码为「服务端无掩码帧」与「客户端掩码帧（使用 RFC 6455 §5.7 中的固定密钥 `0x37fa213d`）」，逐比特打印二进制与十六进制对照。

### ② 为什么这么做
很多人读位图时容易把最高位（MSB，bit 7）和最低位（LSB，bit 0）弄反，或者把 `FIN=1` 算成 `0x01` 而不是 `0x80`。亲手跑一遍比特位拼接，就能彻底确认大端序与位偏移。

### ③ 怎么操作
在终端执行：

```bash
python3 -c '
payload = b"Hello"
mask_key = bytes([0x37, 0xfa, 0x21, 0x3d])

# 1. 服务端无掩码帧: FIN=1(0x80) | Opcode=Text(0x01) = 0x81; MASK=0 | Len=5 = 0x05
srv_frame = bytes([0x80 | 0x01, len(payload)]) + payload
print("服务端帧 (Hex):", " ".join(f"{b:02x}" for b in srv_frame))
print("首字节二进制  :", f"{srv_frame[0]:08b}  (FIN={srv_frame[0]>>7}, RSV={(srv_frame[0]>>4)&7:03b}, Opcode=0x{srv_frame[0]&0xf:x})")
print("次字节二进制  :", f"{srv_frame[1]:08b}  (MASK={srv_frame[1]>>7}, Len={srv_frame[1]&0x7f})")

# 2. 客户端掩码帧: MASK=1(0x80) | Len=5 = 0x85
masked = bytes(payload[i] ^ mask_key[i % 4] for i in range(len(payload)))
cli_frame = bytes([0x81, 0x80 | len(payload)]) + mask_key + masked
print("\n客户端帧 (Hex):", " ".join(f"{b:02x}" for b in cli_frame))
print("异或还原验证  :", bytes(masked[i] ^ mask_key[i % 4] for i in range(len(masked))).decode())
'
```

### ④ 你应该看到什么 & 怎么看懂输出

```text
服务端帧 (Hex): 81 05 48 65 6c 6c 6f
首字节二进制  : 10000001  (FIN=1, RSV=000, Opcode=0x1)
次字节二进制  : 00000101  (MASK=0, Len=5)

客户端帧 (Hex): 81 85 37 fa 21 3d 7f 9f 4d 51 58
异或还原验证  : Hello
```

重点观察三处：
1. `81 05 48 65 6c 6c 6f` 与 `81 85 37 fa 21 3d 7f 9f 4d 51 58` 与 **RFC 6455 §5.7** 给出的官方十六进制示例**逐字节完全一致**。
2. 同样是 5 字节的 `"Hello"`，服务端帧头仅 **2 字节**，客户端帧头多出 **4 字节 Masking-Key**（共 6 字节）。
3. 掩码是完全对称的运算：`plain ^ key = masked`，`masked ^ key = plain`——所以编码与解码复用同一个 `MaskBytes` 原语。

---

## 实验 2：观察 125 / 126 / 65535 / 65536 四个长度跳变点

### ① 我们在做什么
用一段极简脚本打印载荷长度跨越三档边界时，帧头字节数和十六进制编码的跳变。

### ② 为什么这么做
RFC 6455 §5.2 要求**最小长度编码**（Minimal-Length Encoding）。理解这 4 个边界值，写解码器时才不会漏掉「恶意对端用 16-bit 编码 125」的协议违规检测。

### ③ 怎么操作

```bash
python3 -c '
import struct

for n in [0, 125, 126, 65535, 65536]:
    if n <= 125:
        hdr = bytes([0x82, n])
        tier = "7-bit"
    elif n <= 65535:
        hdr = bytes([0x82, 126]) + struct.pack("!H", n)
        tier = "7+16-bit (uint16 Big-Endian)"
    else:
        hdr = bytes([0x82, 127]) + struct.pack("!Q", n)
        tier = "7+64-bit (uint64 Big-Endian)"
    print(f"len={n:<6d} | {tier:<28s} | hdr_bytes={len(hdr):2d} | hex={hdr.hex(\" \")}")
'
```

### ④ 你应该看到什么 & 怎么看懂输出

```text
len=0      | 7-bit                        | hdr_bytes= 2 | hex=82 00
len=125    | 7-bit                        | hdr_bytes= 2 | hex=82 7d
len=126    | 7+16-bit (uint16 Big-Endian) | hdr_bytes= 4 | hex=82 7e 00 7e
len=65535  | 7+16-bit (uint16 Big-Endian) | hdr_bytes= 4 | hex=82 7e ff ff
len=65536  | 7+64-bit (uint64 Big-Endian) | hdr_bytes=10 | hex=82 7f 00 00 00 00 00 01 00 00
```

重点观察：
- `125 = 0x7d` 是 7-bit 直接表达的最后一站；
- `126 = 0x7e` 触发 2 字节大端序扩展；
- `65536 = 0x00010000` 触发 8 字节大端序扩展，且最高位（第 1 个扩展字节的 bit 7）必须为 `0`。
