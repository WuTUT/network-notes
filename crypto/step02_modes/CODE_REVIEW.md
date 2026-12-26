# Step 1 & Step 2 Code Review 与 Go 密码学编程备忘

> 本备忘录记录了完成 `step01_des/des.go` 与 `step02_modes/modes.go` 后的代码审查总结，包含**边界小缺陷**、**Go 惯用写法 Tricks** 以及 **标准库 `crypto/subtle` 的实战用法**，方便后续在 Step 3~4 和 Mini-Gateway Lab 3 中随时回查。

---

## 一、2 个值得注意的边界小缺陷

### 1. `DecryptECB` 错误类型与契约不一致
位置：`modes.go` — `DecryptECB`
```go
if len(ciphertext) == 0 || len(ciphertext)%c.BlockSize() != 0 {
	return nil, ErrInvalidPadding // 应为 ErrInvalidBlockSize
}
```
按函数契约，密文为空或不是块大小整数倍时应返回 `ErrInvalidBlockSize`；只有解密后去填充失败才返回 `ErrInvalidPadding`。

### 2. `byte(blockSize)` 的隐蔽整数截断风险
位置：`modes.go` — `PKCS7Unpad`
```go
// 当前写法：当 blockSize == 256 时，byte(256) 会截断成 0
padLen := data[len(data)-1]
if padLen == 0 || padLen > byte(blockSize) { ... }

// 推荐写法：先转 int 再比较，既防截断又减少后续强转
padLen := int(data[len(data)-1])
if padLen == 0 || padLen > blockSize { ... }
```

---

## 二、Go 惯用写法与性能 Tricks

### 1. 一次性分配目标切片，避免 `append` 二次扩容拷贝
在 `PKCS7Pad` 中，先 `make([]byte, len(data))` 再循环 `append` 会在第一次 `append` 时触发底层数组重新分配和全量拷贝。直接按最终长度分配：
```go
res := make([]byte, len(data)+padLen)
copy(res, data)
for i := len(data); i < len(res); i++ {
	res[i] = byte(padLen)
}
```

### 2. 善用 Go 1.21+ 内置 `min` 和标准库 `slices`
- **拷贝切片**：`cnt := slices.Clone(iv)` 一行替代 `make + copy`。
- **截断末块长度**：`curLen := min(bs, len(input)-i)` 一行替代 `if curLen+i > len(input)` 判断。
- **反序子密钥**：`slices.Reverse(subKeys[:])`（已在 `des.go` 中漂亮地用上了！）。
- **缓存接口调用**：在循环外写 `bs := c.BlockSize()`，既简洁又能省去循环里的虚接口调用。

### 3. CBC 链式更新 `prev` 指针，消除 `if i != 0` 分支
在循环末尾更新局部变量 `prev = ciphertext[i : i+bs]` 只修改切片头指向，不会修改调用方传入的 `iv` 底层数组：
```go
prev := iv
for i := 0; i < len(padded); i += bs {
	chunk := padded[i : i+bs]
	subtle.XORBytes(chunk, chunk, prev)
	c.EncryptBlock(ciphertext[i:i+bs], chunk)
	prev = ciphertext[i : i+bs]
}
```

### 4. 子密钥预计算（真实密码库的性能关键）
当前 `step01_des.EncryptBlock(block, key)` 每次加密 8 字节都会重新调用 `GenerateSubKeys(key)`。真实密码库（如 Go `crypto/des`）会在 `NewCipher(key)` 构造结构体时把 16 轮子密钥预计算并缓存起来，加密大数据流时密钥编排只执行一次。

---

## 三、`crypto/subtle` 标准库实战速查

`crypto/subtle` 专门提供**恒定时间（Constant-Time）操作**和**字长/SIMD 加速位运算**，用于防范**计时侧信道攻击（Timing Attack）**。

> **为什么普通 `bytes.Equal` 或早退 `for` 循环在密码学里很危险？**  
> 遇到第一个不相等的字节就立刻 `return false` 会导致：前 1 字节错耗时 1ns，前 15 字节对第 16 字节错耗时 15ns。攻击者通过统计微妙的耗时差异，可以逐字节猜出合法的 MAC 签名、Token 或 Padding！

### 最常用的 3 个函数

| 函数 | 作用 | 典型场景 |
| :--- | :--- | :--- |
| `subtle.XORBytes(dst, x, y)` | 按 `min(len(x), len(y))` 批量异或（底层汇编/字长优化） | 替代手写 `bytesXor`（CBC、CTR 异或） |
| `subtle.ConstantTimeCompare(x, y)` | 恒定时间比较两段字节是否相等（相等返回 `1`，不等返回 `0`） | **校验 HMAC / AEAD Auth Tag / Token（Step 4 必用）** |
| `subtle.ConstantTimeByteEq(x, y)` | 无分支恒定时间比较两个字节（相等返回 `1`，不等返回 `0`） | 无早退分支的 `PKCS7Unpad` 校验 |

### 用法示例

```go
// 1. 替代手写 bytesXor（自动按较短切片长度异或）
subtle.XORBytes(dst, src1, src2)

// 2. 校验 MAC / 签名（永远不要用 bytes.Equal！）
if subtle.ConstantTimeCompare(gotMAC, wantMAC) != 1 {
	return ErrAuthFailed
}

// 3. 无早退分支的 PKCS#7 填充校验
good := 1
for i := len(data) - padLen; i < len(data); i++ {
	good &= subtle.ConstantTimeByteEq(data[i], byte(padLen))
}
if good != 1 {
	return nil, ErrInvalidPadding
}
```
