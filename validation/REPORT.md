# 创意工坊订阅 Warden — 真实运行 / 采样 / 压测验收报告

- 任务：`batch67-go-game-other-03`（模块 `gsb/batch67-go-game-other-03`，包 `task`）
- 实现：`workshop_subscription_warden.go`（原 172 行纯桩，所有入口返回 `errNotImplemented`，本轮完整实现）
- 环境：`go1.23.4 linux/amd64`；AMD Ryzen 7 9700X（8 核 16 线程，`nproc=16`）；WSL2 内核 `6.18.58.1-microsoft-standard-WSL2`
- 日期：2026-12-09（Asia/Shanghai）
- 一键复现：`bash validation/run_validation.sh`（缓存/二进制/日志/profile/trace/JSON 全部落在 `.runtime/`，已被 `.gitignore` 忽略）

## 结论

两个硬性阈值在**同一份最终实现**上同时、反复满足；官方 15 个用例与新增 6 个回归用例（含 1 个 64 条切换基准）在普通模式、`-race`、`-count=20`、连续 10 轮独立 harness、20 万操作并发混沌下全部通过：

| 验收项 | 阈值 | 实测（最终代码，见 `.runtime/runs/*.json`） | 结论 |
| --- | --- | --- | --- |
| 目标一：准入字节利用率 | ≥ 预算 90% | 100 个确定性 64 条目打包种子：最差 **96.931%**、聚合 **98.791%**、低于 90% 的种子 **0** | 达标 |
| 目标一：超支字节 | 0 字节 | 打包套件 `overrun_bytes_total=0`；累计 26,400 次随机试验 `overrun_trials=0`；1500 步随机生命周期逐操作审计 `BudgetLeft≥0` 且守恒式成立 | 达标 |
| 目标一：顺序确定性 | 启用/准入顺序不随机 | 同清单重建比对 `order_instability_reruns=0`；头条用例稳定为 `Admitted=[a c] / Deferred=[b]` | 达标 |
| 目标二：64 条单批切换耗时 | < 200 ms | 终审 300 轮：p50 **0.009 ms**、p99 **0.051 ms**、最大 **0.112 ms**；重压 2000 轮/32 worker 最大 **0.221 ms**；`-race` 下最大 **0.251 ms**；基准 `BenchmarkWorkshopCommit64` ≈ **14.8 µs/op** | 远超阈值（约 800–2000 倍余量） |
| 目标二：原子性（部分启用） | 部分启用 0 条 | 3 类故障注入（CRC 错、缺块、替换中失败）全部返回 `ErrBatchVerification`，`Enabled=0` 或旧批次原样保留，整批字节释放，`Rollbacks=1/Commits=0`；`partial_enabled_total=0` | 达标 |
| 并发在线稳定性 | 无崩溃/死锁/泄漏/竞争 | 30k×16、200k×32 混沌与 `-race` 8k×8：`panics=0 unexpected_errors=0 deadlocked=false`，goroutine `3→3` / `1→1`；`go test -race ./... -count=2` 与并发用例 `-count=10/20` 无 `DATA RACE` | 达标 |
| 刁钻边界 | 空值/重复/越界/时序交错不退化 | 空 ID/空 ItemID/空 chunk+CRC0、重复 Item、重复订阅幂等、负 chunk `ErrBadChunk`、超大断块索引 `ErrVerifyFailed`、保留帧边界 `age==R 保留 / age>R 放弃`、预算恰好填满、超大 `int64` 尺寸不溢出、5 种损坏快照 `ErrBadSnapshot` 且现状不变、32 goroutine 同 ID 交错只建 1 个订阅且不重复预留 | 达标 |

## 复现与定位：为什么必须真实运行

仓库初始状态是**纯桩**而非“带 bug 的实现”，只读源码只能看到 `errNotImplemented`。本轮按题面要求用终端工具链先复现、再定位、后验证：

1. **基线复现（官方契约）**：`go test ./... -count=1` → 15 个官方用例全部 `FAIL`，错误均为 `not implemented`（留档 `.runtime/logs/baseline.log`，计数 `--- FAIL: 15`）。
2. **双阈值在原始桩上的真实探针**：用 `git show HEAD:workshop_subscription_warden.go` 的原始桩建独立 replace 模块（`.runtime/stubmodule` + `.runtime/stubrepro`），驱动 64 条目目标一/目标二流程：`Subscribe/Admit/Commit` 全部 `not implemented`，按 Admit 结果计准入字节为 **0**（利用率 0%），切换根本不发生（`.runtime/logs/stub-threshold-probe.log`）。
3. **四类题面症状的可执行复现**：`validation/workshop_acceptance/naive.go` 是一个刻意保留缺陷的对照实现（map 随机遍历、预算紧张时挤掉已准入条目、闭包只按根条目估算、Commit 只启用校验通过子集、Cancel 连已启用内容一起释放、Tick 永不清理）。同一套场景对它反复运行，症状被稳定捕获（每份 JSON 的 `naive_buggy_reference_reproduction`）：
   - 顺序随机 + 挤掉准入：40 次重复出现 **3–4 种**不同顺序，驱逐事件 **67–74 次**；
   - 单条校验失败仍部分启用：64 条中 1 条坏 CRC，朴素 `Commit` 无错误并启用 **63** 条；
   - 取消订阅释放已启用内容：`Cancel` 后 `Enabled=[]`、`BudgetLeft` 回到 1000；
   - 暂存超保留帧仍留盘：`Tick(999)` 后 `Staged=[a]`、`BudgetLeft=900`、返回空；
   - 闭包估算缺陷：`a(10)→c(95)`、预算 100 时根-only 估算 10 放行，真实闭包 105，**超支 5 字节**。
4. **采样/追踪定位性能与不变量**：CPU profile（`.runtime/runs/accept-heavy.cpu.prof`、`.runtime/runs/bench-commit.cpu.prof`，`go tool pprof -top`）显示生产包 `Commit/verifyStagedItem` 采样占比极低，主要开销在 harness 自身造数/随机与 GC；据此把校验热路径从“每 item 新建 `crc32.Hash`”改为 `crc32.Update(0, IEEETable, chunks...)` 流式链，基准 Commit 路径分配由 **69 allocs/op / 3414 B** 降到 **5 allocs/op / 2390 B**，结果与 CRC 用例全部不变。execution trace（`.runtime/runs/accept-heavy.trace.out`）经 `go tool trace` 解析并以 HTTP 200 提供 `/` 与 `/trace.js`。

## 根因映射与实现闭合

所有可变状态由单一 `sync.Mutex` 串行化，导出方法均为指针接收者、不启动内部 goroutine；返回的切片/字节均做拷贝。三个易混层分别用可审计不变量闭合：

- **闭包估算 / 预算层（目标一）**：`Admit` 按 manifest 顺序做确定性扫描；对每个未准入根条目用 root-first DFS 生成去重闭包 `[root, 直接/传递依赖…]`，先汇总**尚未预留**的闭包字节（带 `int64` 溢出检查）与条目数，只有 `当前预留 + 闭包成本 ≤ DiskBudget` 且 `已批条数 + 闭包条数 ≤ MaxBatchItems(≤64)` 时才把整个闭包一次性标记准入并记账；否则只把该 root 记入 `Deferred`，继续扫描后续条目（因此 `[60,70,40]@100` 得到 `[a,c]/[b]`、余量 0）。已准入条目永不被挤掉，顺序只来自切片。预算守恒式 `reserved == Σ(phase=active 子订阅 admittedBytes) + enabledBytes` 由新增测试 `TestWorkshopExtraBudgetConservationRandomLifecycle` 通过 `Snapshot` JSON 周期性审计。超预算闭包/条目按题面允许留待后续批次。
- **暂存清理层**：`Tick(frame)` 仅对 `phase=active` 且 `frame - admitFrame > RetainFrames`（严格“过了保留帧”）的批次放弃：锁内释放整批 `admittedBytes`、清空 chunk map、置 `phaseAbandoned`、`Abandoned++`，按订阅创建顺序返回 ID。`Cancel` 与 `Commit` 回滚走同一套释放逻辑；快照恢复对 magic/version/配置/清单/闭包引用/字节求和/守恒式全部校验，任一不符返回 `ErrBadSnapshot` 且**不替换**当前状态（原子 Restore）。
- **整批切换 / 回滚层（目标二）**：`Commit` 在同一把锁内先对本批全部 `admitted` 条目执行“块索引从 0 连续无缺口 + 按索引顺序流式 CRC32 比对 locked Checksum”；任一失败即 `releaseBatchLocked` 释放**整批**预留与暂存、`Rollbacks++`、返回 `ErrBatchVerification`，全局 `enabled` 与其他订阅预留不动（故障注入 F2 验证旧批次 `[base0,base1,base2]` 与预算原样保留）。全部通过后才原子替换 `enabledOrder/enabledOwner/enabledBytes`，把旧启用批次字节从 `reserved` 扣除并在结果中作为 `Replaced` 返回，新批次字节沿用 Admit 时的预留（不重复记账），随后清空已无需的 chunk 内存，`Commits++`。
- **取消作用域**：`Cancel` 只释放 `phase=active` 的未启用批次（`Released`）；若该订阅正是当前 `enabledOwner`，其条目作为 `Retained` 原样保留、预算不变（官方 `TestCancelReleasesUnenabledOnly` 与新增 `TestWorkshopExtraCancelAfterReplacementKeepsCurrentEnabled` 双向锁定）。
- **并发与边界**：同 ID 并发 `Subscribe/Admit` 由互斥+一次性选择保证只建 1 个订阅、只预留一次（32 goroutine 实测 `Subscriptions=1`、`BudgetLeft=400`）；所有错误均为既有哨兵且 `errors.Is` 可判定；负 chunk → `ErrBadChunk`；未知订阅 → `ErrSubscriptionGone`；未准入 item → `ErrNotAdmitted`；配置边界 `DiskBudget>0 / 1≤MaxBatchItems≤64 / RetainFrames≥1` 在每个入口校验。

## 新增/变更文件

- `workshop_subscription_warden.go`：完整实现（状态机、闭包准入、块校验、原子切换/回滚、取消作用域、保留帧清理、JSON 快照/恢复、统计）。
- `tests/workshop_extra_acceptance_test.go`：目标一打包阈值、目标二 64 条时序+三类原子故障、保留帧边界、替换后取消、并发混合生命周期、`BenchmarkWorkshopCommit64`。
- `tests/workshop_extra_invariant_test.go`：1500 步随机生命周期的预算守恒审计 + 快照恢复。
- `tests/workshop_extra_helpers_test.go`：测试用确定性随机/载荷 helper（与官方 helper 同包复用）。
- `validation/workshop_acceptance/{main,scenarios,naive}.go`：阈值/混沌/边界 harness 与缺陷对照实现，输出 JSON 报告、CPU profile、execution trace。
- `validation/run_validation.sh`：gofmt/vet → 官方+新增 `count=1/20` → `-race` → harness 普通/race → 基准 → 20 万操作重压+采样，任一失败即非零退出。
- `.gitignore`：忽略 `.runtime/` 与 `*.test`。

## 复现命令

```bash
# 若默认 GOCACHE 位于只读 home，先重定向到工作区大盘
export GOCACHE=$PWD/.runtime/gocache GOTMPDIR=$PWD/.runtime/tmp
mkdir -p "$GOCACHE" "$GOTMPDIR"

go test ./... -count=1                      # 21 个测试（官方 15 + 新增 6）
go test ./tests/... -count=20               # 重复/顺序稳定性
go test -race ./... -count=1                # 数据竞争
go test -race ./tests/... -count=10         # 并发用例加压

bash validation/run_validation.sh           # 全量一键验收（含 profile/trace/JSON）

# 单独运行阈值 harness（可调规模）
go run ./validation/workshop_acceptance \
  -rounds 300 -sweep-trials 3000 -workers 16 -chaos-ops 30000 \
  -report .runtime/runs/latest-acceptance.json \
  -cpuprofile .runtime/runs/accept.cpu.prof -trace .runtime/runs/accept.trace.out

go tool pprof -top -nodecount=25 .runtime/runs/accept-heavy.cpu.prof
go tool trace .runtime/runs/accept-heavy.trace.out   # 浏览器查看调度/同步/GC
```

关键留档：`.runtime/logs/baseline.log`（桩基线 15 FAIL）、`.runtime/logs/stub-threshold-probe.log`（原桩双阈值探针）、`.runtime/logs/validation-20261209-045521.log`（终审全流程）、`.runtime/logs/validation-20261209-050441.log`（测试 helper 改名后对当前精确树的完整复跑：21 测试、count=20、race×3、三份 JSON 全 `passed`、`DATA RACE=0`、`VALIDATION_SCRIPT_DONE`；本次 64 条切换 max 0.096 ms、重压 max 0.224 ms、Benchmark 12.2 µs/op）、`.runtime/runs/accept-{final,race,heavy}.json` 与 `repeat-1..10.json`（10 连跑）、`.runtime/runs/*.cpu.prof` 与 `*.trace.out`、`.runtime/logs/bench-commit.log`。
