# Lab 8 前置实操手册：用 `go test -benchmem` 亲眼定位逃逸与堆分配

> **实操定位**：纯本地、零外部依赖，3 分钟用 Go 自带的逃逸分析命令看懂为什么“看起来很无害的一行切片写法”会在热路径上制造大量堆分配与 GC 停顿。

---

## 实验：用 `-gcflags="-m"` 观察堆逃逸

### ① 我们在做什么
对 Lab 1 的 `framer.go` 跑一次 Go 编译器逃逸分析，亲眼看到哪些变量留在了栈上、哪些变量逃逸到了堆上（触发 GC）。

### ② 为什么这么做
做 Go 性能优化最忌讳“凭感觉瞎猜”。学会看 `go test -bench=. -benchmem` 的 `B/op`、`allocs/op` 以及 `-gcflags="-m"` 的 `escapes to heap`，才能像性能工程师一样精准下手。

### ③ 怎么操作
在仓库根目录运行：

```bash
go build -gcflags="-m" ./websocket/lab01_framing
```

### ④ 你应该看到什么 & 怎么看懂输出

你会看到类似下面的编译器诊断输出：
- `... does not escape`：变量留在栈上，函数返回即自动回收，**零 GC 压力**；
- `... escapes to heap`：变量逃逸到堆上，每次调用都会产生 1 次 `allocs/op`（例如 `make([]byte, payloadLen)`、`net.Buffers` 装箱成接口值等）。

在 Lab 8 中，你的核心任务就是借助 **64-bit 字长批处理** + **`sync.Pool` 指针复用** + **栈上小数组**，把热路径上的 `allocs/op` 压到真正的 **`0`**！
