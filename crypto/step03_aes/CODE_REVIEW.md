# Step 3（AES-128）Code Review 与 Go 性能/安全备忘

> 总体评价：[`aes.go`](aes.go) 写得非常漂亮！你已经自然地用上了 `subtle.XORBytes`、`slices.Clone`、Go 1.22+ 的 `for i := range N`、多重赋值交换（`ShiftRows` 三行极优雅）、预计算子密钥 `roundKeys [11][16]byte` 以及 `type State [16]byte` 挂方法。  
> 以下从 **Go 内存分配（Zero-Alloc）**、**API 边界防呆** 和 **密码学恒定时间 Trick** 三个角度总结 5 条进阶建议。

---

## 1. 警惕热路径堆分配：用栈上定长数组替代 `slices.Clone` / `make`

### 问题 A：`MixColumns` 里的 `slices.Clone`（[`aes.go#L124`](aes.go#L124)）
每加密 16 字节会跑 9 轮 `MixColumns` × 4 列 = **36 次 `slices.Clone`**。`slices.Clone` 每次都会分配新切片，放在加密热路径里会产生大量短命小对象。

**Zero-Alloc 改法 1（栈上定长数组）**：
```go
var colBuf [4]byte
copy(colBuf[:], s[col*4:col*4+4])
```

**Zero-Alloc 改法 2（直接拆 4 个局部变量，性能最好且最清晰）**：
```go
for col := range 4 {
	i := col * 4
	a0, a1, a2, a3 := s[i], s[i+1], s[i+2], s[i+3]
	s[i+0] = xtime(a0) ^ (xtime(a1) ^ a1) ^ a2 ^ a3
	s[i+1] = a0 ^ xtime(a1) ^ (xtime(a2) ^ a2) ^ a3
	s[i+2] = a0 ^ a1 ^ xtime(a2) ^ (xtime(a3) ^ a3)
	s[i+3] = (xtime(a0) ^ a0) ^ a1 ^ a2 ^ xtime(a3)
}
```
直接省掉了 `slices.Clone`、局部矩阵 `mat` 和 `switch` 分支！

### 问题 B：`generateRoundKeys` 与 `EncryptBlock` 的栈分配习惯
- [`aes.go#L48`](aes.go#L48)：`words := make([][4]byte, 44)` 可直接写成 **`var words [44][4]byte`**（编译期确定大小，零堆分配）。
- [`aes.go#L18`](aes.go#L18)：`s := &State{}` 可直接写成 **`var s State`**——Go 会自动对 `s` 取地址来调用指针接收者方法（`s.SubBytes()`），语义更干净。

---

## 2. 公开接口的防呆校验：`EncryptBlock` 检查切片长度

在 [`aes.go#L16-L19`](aes.go#L16-L19)：
```go
func (a *AES128) EncryptBlock(dst, src []byte) {
	if len(src) < 16 {
		panic("step03_aes: input not full block")
	}
	if len(dst) < 16 {
		panic("step03_aes: output not full block")
	}
	...
}
```
如果不校验，调用方不小心传了 8 字节 `src` 时，`copy(s[:], src)` 会静默把后 8 字节当成 `0x00` 加密而不报任何错。Go 标准库 `crypto/aes` 的 `Encrypt` 也是直接做 `len < BlockSize` 校验并 `panic`。

---

## 3. 无分支（Branchless）恒定时间 `xtime`

当前 [`aes.go#L90-L95`](aes.go#L90-L95) 用了 `if b&0x80 != 0` 分支。在生产级密码学里，依赖敏感数据的 `if` 分支可能因为 CPU 分支预测耗时差异泄露比特信息。

一个经典的 Go 无分支位运算 Trick（1 行搞定）：
```go
func xtime(b byte) byte {
	// b >> 7 要么是 0，要么是 1
	// 在 uint8 下取负：-byte(0) == 0x00，-byte(1) == 0xFF（补码全 1 掩码！）
	return (b << 1) ^ (-(b >> 7) & 0x1b)
}
```
- 最高位为 `0`：`-(0) & 0x1b == 0x00` → 结果为 `b << 1`；
- 最高位为 `1`：`-(1) & 0x1b == 0x1b` → 结果为 `(b << 1) ^ 0x1b`；
- 全程**零分支**！

---

## 4. Go 风格细节

- **方法接收者命名一致**：[`aes.go#L33`](aes.go#L33) `DecryptBlock` 写了 `func (d *AES128)`，其他方法都是 `(a *AES128)`，Go 规范建议同一类型保持一致。
- **常量矩阵上提**：[`aes.go#L116`](aes.go#L116) 的 `mat` 每次调用都在函数内定义，若保留矩阵写法建议提到包级变量 `var mixMatrix = ...`。

---

## 5. 延伸知识：为什么现代 CPU 要专门造 `AES-NI` 指令？

在纯软件实现里，即便是 `sBox[b]` 查表，在极端攻击场景下也可能面临 **Cache-Timing（缓存计时侧信道）攻击**（不同索引命中 CPU L1 Cache 行的微妙耗时差可能泄露密钥信息）。  
因此现代 x86/ARM 处理器直接在硅片里内置了 **`AES-NI` / ARMv8 Crypto** 硬件指令——一条 `AESENC` 指令就能在**恒定时间**内一次性完成 `SubBytes + ShiftRows + MixColumns + AddRoundKey`，既杜绝缓存侧信道，又让吞吐量暴涨到每秒数 GB（Go 标准库 `crypto/aes` 会自动检测并使用这些硬件指令）。
