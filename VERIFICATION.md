# GSS 安全上下文：重放/越窗/轮换/方向 验收与验证报告

模块：`gsb/batch67-go-safety-auth-16`（包 `task`）
实现：`gssapi_message_context.go`
可见用例：`tests/test_gssapi_message_context_test.go`（15 个，全部通过）

## 结论

- 目标一：**200,000 条混合报文**（重复序号 59,893、窗口外序号 40,065、方向攻击 16,108、篡改 16,105、诚实帧 67,829）中，重复/越窗/方向/篡改被接受 **0 次**。
- 目标二：单条 `Open` 仅做 **1 次 O(1) 位图窗口判定（`BenchmarkWindowAccept` ≈ 1.0 ns/op、0 allocs，无扫描）**；每方向窗口状态为 **1 个 `uint64` 位图（≤64 条目）**；单流核验吞吐 ≈ **1.09e6 msg/s**，24 条并发有序长连接聚合 ≈ **4.47e5 msg/s**，压测混合吞吐 ≈ **7.3e5 attempts/s**，均远高于 **20,000 msg/s** 阈值。
- 稳定性：`go test -race -count=3 ./tests/ .` 零 DATA RACE；`go test -race ./...`（含完整 200k）通过；16 goroutine 同报文扇出每组恰好 1 成功；128 轮轮换交错 + 跨代重放 0 违规；3 次引擎反复运行 goroutine 数回落到基线（无泄漏）；100 万条浸泡 1.74s、RSS 峰值 122 MB、0 违规。

## 复现命令

```bash
# 若默认 GOCACHE 只读，先指定可写缓存（本环境必需）
export GOCACHE=/tmp/gss74282-gocache GOPATH=/tmp/gss74282-gopath

go test ./...                                   # 15 个规格用例 + 200k 验收 + 边界/泄漏/白盒窗口
go test -race -count=1 ./...                    # 竞态检测（含完整 200k）
go test -race -count=10 -run TestReplayAcceptedOnceUnderConcurrency ./tests/
go test -run '^$' -bench '.' -benchtime=200000x -benchmem ./...

# 一键完整验收（gofmt/vet/普通+race/重复/四组矩阵/bench/pprof/trace/JSON 判定）
bash scripts/run_acceptance.sh
# 产物：artifacts/validation/<stamp>/（JSON 报告、cpu/heap/mutex pprof、trace、日志）
# 稳定副本：artifacts/gss-acceptance-200k.json
```

单独压测：

```bash
go build -o /tmp/gss-loadtest ./cmd/gss-loadtest
/tmp/gss-loadtest -n 200000 -workers 16 -span 64 \
  -out /tmp/report.json -cpuprofile /tmp/cpu.pprof -mutexprofile /tmp/mutex.pprof -trace /tmp/t.trace
```

## 题面异常 → 失守环节 → 修复

1. **轮换未确认却用新代际解报文**：`Seal` 在 `GssRotating` 期间始终使用最后已确认代际 `ctx.Generation`（提议代际只存于 `Pending`）；`Open` 选钥时， presented generation 若处于 `Pending` 直接返回 `ErrRotationPending`，只有活跃代际与“曾确认代际”保留密钥可校验在途旧报文，未知代际按 `ErrIntegrity` 失败关闭。`ConfirmRotation` 仅接受已提议代际（否则 `ErrInvalidRequest`），确认后才提升 `Generation`。
2. **轮换后旧序号被当新报文再交付**：接收窗口与“每方向单调发送序号”**跨代际持久化**（且随快照序列化），轮换不重置重放状态；序号按 `(context, direction)` 单调节点分配，杜绝代际内序号复用导致的缓存清零。跨代重放旧报文仍被同一窗口/位图判为 `ErrSequenceReplay`。
3. **完整性可算即可重放 / 方向不符未拒绝**：完整性为 HMAC-SHA256，MAC 输入以长度前缀规范化绑定 `contextID‖direction‖generation‖sequence‖payload`（含域分隔），常量时间比较；先做方向枚举校验（`initiator/acceptor`，非法如 `relay` → `ErrDirectionMismatch`），再验 MAC（方向互换等改字段导致 AAD 不符 → `ErrIntegrity`），**认证通过后才触碰窗口**，非法帧无法污染窗口。
4. **并发偶发失守**：所有上下文/窗口/计数状态由单一 `sync.Mutex` 保护，“窗口判定 + 置位”在同一临界区原子完成；16 路同报文并发 `Open` 严格 1 成功、15 `ErrSequenceReplay`。无包内 goroutine/定时器，工作池均 `WaitGroup` 汇合，配合 `-race` 与泄漏测试验证。

## 窗口语义（与可见边界用例精确对齐）

每方向一个 `gssWindow{High uint64; Mask uint64}`：`High` 为已接受的最大序号，`Mask` 的第 `d` 位记录 `High-d` 是否消费。判定 `windowAccept` 为单次字运算：

- 首条任意序号直接锚定 `High=seq`；
- `seq>High`：位图按差值左移淘汰旧位并置新位；
- `seq≤High`：`offset=High-seq`；当 `offset >= WindowSpan-1`（即 `seq <= High-WindowSpan+1`，正是 `WindowSpan=8,High=9` 时拒绝 seq=1、2 的边界）返回 `ErrSequenceOutOfWindow`；位已置返回 `ErrSequenceReplay`；否则置位接受。

该边界为**失败闭合的保守窗口**（比 RFC 常见 `[High-W+1,High]` 多淘汰最老一边），任何重复/越窗都不可能返回成功；`WindowSpan≤64` 时状态恒为一个机器字。允许的权衡旋钮是 `WindowSpan`（跨度越大可容忍乱序越深、位图仍 ≤64 位）与压测并发/批处理，本实现取 `span=64` 同时满足条目上限与吞吐。

## 验证证据（final-055858）

| 场景 | 结果 |
| --- | --- |
| `go test ./...`（含 15 规格 + ZZ 200k + 边界 + 泄漏 + 白盒窗口） | PASS |
| `go test -race -count=1 ./...`（完整 200k） | PASS，0 DATA RACE |
| `go test -race -count=3 ./tests/ .` | PASS（tests 30.5s），0 race |
| 200k span64 w16（验收基线） | false_accepts=0；ordered 96000/96000；open_seq=1.09e6/s；ordered=4.47e5/s |
| 200k span8 w16（小窗口） | false_accepts=0（611 个极端调度滞后诚实帧被正确判越窗） |
| 200k span64 w32 / 300k span16 w8 | false_accepts=0 |
| 种子×并发扫描（span 8/32/48/64，workers 1/12/48/64，n=100k） | 全部 pass，false=0 |
| 1,000,000 浸泡 | pass，false=0，1.74s，RSS 峰值 122MB，0 panic |
| 扇出恰好一次（64 组 ×32 并发同报文） | 64/64 组 success=1 |
| 轮换交错（128 周期，提议/确认/在途旧报文/跨代重放） | rotation_violations=0 |
| 快照/恢复 + 拒绝坏快照原子性 + 空快照 | PASS（可见用例与 `TestZZGssEdgeBoundaries`） |
| `BenchmarkWindowAccept` | 1.028 ns/op，0 B/op，0 allocs |
| `BenchmarkGssOpenSequential` | ~1.03 µs/op，≈9.7e5–1.09e6 open/s |
| CPU pprof 热点 | `crypto/sha256`+`hmac`+分配；窗口判定不在热点（≈免费） |

## 新增文件

- `internal/gssload/engine.go`：预言机驱动的混合压测引擎（200k 脚本、扇出、轮换、快照交接、有序长连接流、吞吐采样、JSON 报告）。
- `cmd/gss-loadtest/main.go`：终端压测入口，输出 JSON 与 cpu/heap/mutex/trace。
- `tests/zz_gss_acceptance_test.go`：把 200k/0 阈值固化进 `go test`（`GSS_ACCEPT_N` 可调）。
- `tests/zz_gss_edge_test.go`：空值/截断/未知上下文/质量边界/坏快照原子性/撤销/无 goroutine 泄漏。
- `tests/zz_gss_bench_test.go`：Seal/Open 基准。
- `gss_window_internal_test.go`：窗口边界表与长流有界状态白盒测试。
- `scripts/run_acceptance.sh`：一键、可重复、带阈值判定的验收脚本。
- `artifacts/validation/final-055858/`：最终一轮全部日志/JSON/pprof/trace；`artifacts/gss-acceptance-200k.json` 为基线报告稳定副本。
