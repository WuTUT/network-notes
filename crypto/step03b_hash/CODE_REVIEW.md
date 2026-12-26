# Step 3b（SHA-256 & 长度扩展攻击）Code Review 与 Go 进阶备忘

> 总体评价：[`sha256.go`](sha256.go) 写得非常老辣！几个亮点尤其值得夸赞：
> - [`sha256.go#L19`](sha256.go#L19) 的 `-(rawLen + 1 + 8) & 63` 是极度优雅的 2 的幂对齐位运算，比嵌套取模干净得多；
> - [`sha256.go#L96`](sha256.go#L96) 用上了 Go 1.20+ 的切片转定长数组 `[64]byte(...)`；
> - [`sha256.go#L127-L131`](sha256.go#L127-L131) 在 `LengthExtensionAttack` 中直接复用 `Pad(appendData)` 再覆写末尾 8 字节总比特长度，巧妙利用了“前面已是 64 字节倍数不影响尾部对齐”的性质；
> - `ExpandBlock` 与 `Compress` 全程栈上数组，零堆分配。

以下总结 **4 条 Go 性能优化与工程实践建议**：

---

## 1. 利用 Go 的「零值初始化」，把 `Pad` 从 4 次分配压成 1 次！

当前 [`sha256.go#L17-L27`](sha256.go#L17-L27) 触发了多次内存分配与扩容：
1. `slices.Clone(msg)`（第 1 次分配）
2. `append(result, 0x80)`（容量满，触发扩容拷贝）
3. `bytes.Repeat([]byte{0x00}, paddingLen)`（额外分配临时全 0 切片再拷贝）
4. `append(result, lenData[:]...)`（可能再次扩容）

**Go Trick**：`make([]byte, totalLen)` 分配出来的切片**天生全部初始化为 `0x00`**，根本不需要 `bytes.Repeat`！

```go
func Pad(msg []byte) []byte {
	rawLen := len(msg)
	paddingLen := -(rawLen + 1 + 8) & 63
	totalLen := rawLen + 1 + paddingLen + 8

	result := make([]byte, totalLen) // 中间 paddingLen 个字节默认就是 0x00
	copy(result, msg)
	result[rawLen] = 0x80
	binary.BigEndian.PutUint64(result[totalLen-8:], uint64(rawLen)*8)
	return result
}
```
- **仅 1 次内存分配**，零扩容，且连 `bytes` 和 `slices` 包都省掉了！
- 同理，`LengthExtensionAttack` 里构造 `forgedSuffix` 也可以直接 `make([]byte, 1+origPadLen+8+len(appendData))` 一次分配到位。

---

## 2. 真实密码库如何哈希 10 GB 文件？（流式 `hash.Hash` vs 一次性 `Pad`）

当前的 `Sum256(msg)` 先把整份 `msg` 拷贝了一份做 `Pad`——如果输入是一个 2 GB 文件，内存会瞬间翻倍到 4 GB。

Go 标准库 `crypto/sha256` 实现的是流式接口 `hash.Hash`（继承 `io.Writer`），核心结构体只占约 **100 字节恒定内存**：
```go
type digest struct {
	h   [8]uint32 // 当前 256-bit 内部状态
	x   [64]byte  // 仅缓存未凑满 64 字节的尾巴
	nx  int       // x 中当前已缓冲的字节数 (0..63)
	len uint64    // 累计写入的总字节数
}
```
- `Write(p []byte)` 时：每凑满 64 字节就**原地直接调用 `Compress(&d.h, block)` 消费掉**，绝不拷贝整份输入；
- 只有最后调用 `Sum()` 时，才对尾巴 `x[:nx]` 做一次 1~2 块的填充并压缩。

---

## 3. Go 1.17+ 零拷贝切片转数组指针 Trick

你在 [`sha256.go#L96`](sha256.go#L96) 用了 Go 1.20+ 的值转换：
```go
Compress(&state, [64]byte(paddingMsg[i*64:i*64+64])) // 会拷贝 64 字节到栈上
```
如果底层函数签名接收指针 `Compress(state *[8]uint32, block *[64]byte)`，Go 1.17+ 支持**零拷贝直接转成定长数组指针**：
```go
Compress(&state, (*[64]byte)(paddingMsg[i*64:i*64+64]))
```
在高频哈希大数据流时可以省去每 64 字节一次的栈拷贝。

---

## 4. Go Doc 注释位置与辅助函数命名

- **Doc 注释必须紧贴函数声明**：[`sha256.go#L29-L40`](sha256.go#L29-L40) 与 [`L51-L61`](sha256.go#L51-L61) 把内部辅助函数 `th0f`/`th1f`、`r0a`/`r1e` 插在了 `// ExpandBlock ...` 和 `// Compress ...` 注释下方，导致 `go doc` 和 IDE 悬停文档会把 `ExpandBlock` 的注释误绑到 `th0f` 上。建议把辅助函数放在公开函数下面。
- **辅助函数命名**：`th0f`/`th1f` 和 `r0a`/`r1e` 建议按 FIPS 180-4 标准命名为 `sigma0`/`sigma1` 和 `bigSigma0`/`bigSigma1`，过几个月回看依然一目了然。
