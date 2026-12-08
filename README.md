# batch67-go-game-av-03

模块路径：`gsb/batch67-go-game-av-03`
包名：`task`
实现文件：`gapless_priming_trim.go`
用例目录：`tests/`

## 题面

两段音频首尾相接播放时，接缝处多出约两百个样本的静音，播完末尾又少掉几十个样本；同一份编码配置只把缓冲区大小换一档，成品总样本数就跟着变，和声明的时长对不上。带编辑清单的素材里，空隙段被填成了噪声，重叠段则把前一段的尾部整段吞掉。

目标：必须在真实运行/采样/压测中复现并定位，只读源码无法判断。目标一：样本记账准确，验收阈值是呈现样本总数与声明样本数之差为 0、接缝静音样本数为 0、重叠段截断长度与应截断长度之差为 0；目标二：内存占用有界，验收阈值是每轨缓存的样本数不超过声明样本数的 1.5 倍、峰值常驻内存不超过 512 MB。同时必须保证并发在线稳定性（无崩溃、死锁、泄漏）与刁钻边界（空值、重复、越界、时序交错）不退化；必须使用终端工具链反复运行、采样、压测与追踪验证，只读源码无法判断。两者相互制约，允许在缓冲区大小与跨缓冲区结转之间权衡，但不得以整块丢弃或截断凑数换更低占用；验收必须同时满足两个阈值，并保证功能正确。

## 运行方式

```bash
go test ./...
```

## 实现与验收验证

核心实现位于 `gapless_priming_trim.go`，另有白盒验收测试 `gapless_acceptance_test.go`、`gapless_snapshot_concurrent_test.go` 与终端压测工具 `verify/`。

- 样本记账（目标一）：每条轨仅维护一条样本缓冲；`Push` 用跨缓冲区结转的 `PrimingRemaining` 游标跳过前导 priming，分块大小与切分点不影响累计计数；`FinishTrack` 从尾部精确扣除 `PaddingSamples`，并校验呈现媒体数恰等于 `DeclaredSamples`，不符则整轨标记 `Rejected` 并返回 `ErrAccountingMismatch`。
- 编辑清单：空隙条目写入精确零段（`make` 零值 + 显式拷贝，不复用陈旧缓冲）；媒体条目按清单顺序规划，重叠按“后条目优先”做区间相减，只删除与后段精确相交的样本数，绝不整块吞掉前段；链式重叠与重复条目同样收敛为精确连续时间线；越界引用、超长间隙返回错误并拒绝整轨，全部切片访问均有边界检查与 panic 兜底。
- 内存有界（目标二）：priming 不入库；每轨稳态只保留一条 `float64` 时间线，普通轨长度恰为 `DeclaredSamples`（缓存比 1.0），Finish 后释放原始媒体；`Presented` 返回独立拷贝。
- 并发与快照：单一 `sync.Mutex` 保护全部状态与注册顺序；`Snapshot` 以带 magic/版本的 gob 导出状态与样本，`Restore` 先完整解码并校验再原子替换，坏快照不会改动接收方。

常用验证命令：

```bash
go test ./...                                                     # 公开 15 用例 + 根包验收用例
go test -race ./...                                               # 全量竞态检测
go test ./... -count=20                                           # 重复运行稳定性
go run ./verify -mode=all                                         # 三项阈值 + 缺陷敏感性 + 并发压测 + 内存采样
go run -race ./verify -mode=stress -workers=32 -cycles=200        # 竞态下并发在线压测
GAPLESS_HEAVY=1 go test . -run TestAcceptanceMemoryBound -v      # 白盒每轨缓存比 + VmHWM<512MiB
go test . -bench=BenchmarkAcceptanceLargeTrack -cpuprofile=/tmp/cpu.prof
go run ./verify -mode=all -trace=/tmp/gapless-trace.out           # 随后 go tool trace /tmp/gapless-trace.out
```

本机实测（go1.23.4 linux/amd64，16 核）：会计差值、接缝静音数、重叠截断差值均为 `0`；64 worker × 400 轮共 25,600 条完整生命周期加 6,400 观察循环无错误、goroutine 增量为 0；12 轨 × 2,000,000 样本流式压测 `VmHWM≈466 MiB < 512 MiB`，白盒 8 轨重测 `VmHWM≈306 MiB` 且每轨缓存样本数 `≤ 1.5 × DeclaredSamples`。变异测试（每缓冲区重置 priming 结转 / 重叠整块丢弃前段 / 间隙填噪声）均被测试套件判失败，验证对题述缺陷具备检出力。
