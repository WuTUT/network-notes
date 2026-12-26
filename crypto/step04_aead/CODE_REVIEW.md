# Step 4（AEAD & AES-GCM）Code Review 与收官备忘

> 总体评价：[`aead.go`](aead.go) 非常简洁利落！`slices.Clone`、`slices.Concat`、`subtle.XORBytes`、`subtle.ConstantTimeCompare` 全部用得非常自然，且 `OpenEtM` 严格遵守了「先恒定时间验签，再解密」的铁律。  
> 以下挑出 **2 个真实的边界 Bug** 和 **3 条工程实践建议**：

---

## 一、2 个真实的边界 Bug（生产环境真会踩坑！）

### 1. `OpenEtM` 误杀「空明文」合法包（[`aead.go#L88`](aead.go#L88)）
```go
if len(sealed) <= 32 { // Bug：空明文加密后的 sealed 长度恰好等于 32 字节（0 字节密文 + 32 字节 Tag）！
	return nil, ErrAuthFailed
}
```
在真实代理/虚拟网络隧道 协议（如心跳帧、空控制帧、纯 AAD 认证包）里，**0 字节明文是非常合法的输入**。此时 `SealEtM` 会产出 32 字节的 `sealed`，但 `<= 32` 会把它错误拒收！应改为 **`len(sealed) < sha256.Size`**（即 `< 32`）。

### 2. `initAEAD` 未判 `err` 先调方法，存在空指针 panic 风险（[`aead.go#L113-L116`](aead.go#L113-L116)）
```go
aead, err := cipher.NewGCM(block)
if err != nil { // 必须先检查 err！否则 err != nil 时下面 aead.NonceSize() 会直接 nil pointer panic
	return nil, err
}
if len(nonce) != aead.NonceSize() {
	return nil, errors.New("nonce len invalid")
}
```

---

## 二、3 条 Go 工程与性能建议

### 1. 避免局部变量遮蔽包名（Package Shadowing）
[`aead.go#L109`](aead.go#L109) 写了 `aes, err := aes.NewCipher(key)`，局部变量 `aes` 遮蔽了导入的包名 `crypto/aes`。Go 惯例建议命名为 `block, err := aes.NewCipher(key)`。

### 2. 高频隧道下的零拷贝 MAC 计算
[`aead.go#L76`](aead.go#L76) 的 `slices.Concat(iv, aad, ciphertext, tailtext[:])` 写法非常清爽，但每次调用都会把 `iv + aad + ciphertext + 16B` 重新分配并拷贝一遍。  
在 Mini-Gateway **Lab 3** 这种每秒转发上万帧的加密隧道里，标准做法是利用流式 `hash.Hash`（`io.Writer`）分 4 次 `mac.Write(...)` 写入，**零额外内存拷贝**（或者直接使用 `cipher.NewGCM`，它的 `Seal(dst, nonce, plaintext, aad)` 支持传入复用的 `dst` 缓冲池实现零分配！）。

### 3. 拼写小瑕疵
[`aead.go#L24`](aead.go#L24) 的变量名 `fakeciphtertext` 多了个 `t`（`fakeCiphertext`）。

---

## 三、全系列收官里程碑

至此，你在 `crypto/` 目录下已经亲手打通了现代对称密码学的完整链路：

```text
Step 1 (DES) ──► Step 2 (ECB/CBC/CTR) ──► Step 3 (AES-128) + Step 3b (SHA-256 & 长度扩展) ──► Step 4 (比特翻转 & HMAC & AEAD/AES-GCM)
```

接下来回到 [**Mini-Gateway Lab 3：AEAD 加密隧道与多路复用**](../../netstack/lab03_tunnel/README.md)，你已经彻底掌握了它底层密码学的全部原理与工程红线！
