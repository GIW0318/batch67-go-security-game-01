# Dual Wield Cadence — 真实验证报告

任务：`batch67-go-game-dev-12`。实现保持原有导出 API，只修改 `dual_wield_cadence.go`，并新增独立运行验收 `tests/runtime_acceptance_test.go`。

## 结论

| 验收项 | 阈值 | 真实运行结果 | 结论 |
| --- | --- | --- | --- |
| 目标一：同帧 8 条攻击输入 | 仅 1 次有效结算；耐力恰为单次消耗；其余拒绝率 100% | 10,000 帧采样 × 8 输入 = 80,000 条；每帧 1 accepted、7 rejected、stamina=10；accepted 始终为当前手最小有效序号；70,000 条非选中输入全部拒绝且扣费为 0。trace 批次重复 20 次后为 200,000 帧 / 1,600,000 输入 | 达标 |
| 目标一：收招中再次提交 | accepted=0，stamina=0，拒绝率 100% | 同帧测试第二帧 8/8 返回 `recovering`；总 `Stats.Rejected=15` | 达标 |
| 目标二：普通双手交替 | 另一手等待帧误差 0；攻击手收招剩余帧严格等于 `WindupFrames+RecoveryFrames` | 200 轮/次 × trace 20 次 = 4,000 轮；每轮在第 1..4 帧均拒绝，第 5 帧当前手才切换，等待误差 0；收招始终精确为 5（配置 2+3） | 达标 |
| 目标二：强制换手 | 收招中换手附加 `StaggerFrames`，硬直结束即可由新手攻击，旧手收招账不被跳过 | 公开用例与边界矩阵通过；硬直 4 帧，`Advance(4)` 后旧主手仍剩 1 帧、副手可攻击 | 达标 |
| 副手伤害/效果隔离 | 副手伤害按百分比；不携带主手专属效果 | 副手 100×60%=60；主手 `cleave` 不出现在副手，副手自身 `quick` 正常 | 达标 |
| 卸下主手 | 副手转主手并重置交替序 | `Alternation=0`、`CurrentHand=main`；副手剩余收招转移为主手收招，未被清零 | 达标 |
| 并发稳定性 | 无崩溃/死锁/泄漏/race | `-race ./... -count=5`、`-race -shuffle=on -count=5`、采样+并发 `-race -count=10` 全绿；24 workers × 400 iterations 反复混合 SubmitFrame/Advance/Snapshot/Restore | 达标 |
| 边界 | 空值、重复、越界、时序交错不退化 | nil frame、非法/负序号、空 hand、重复武器、负快照/未知字段/损坏快照、巨大 Advance、硬直中二次换手均通过；坏快照原子拒绝且状态不变 | 达标 |
| 回归 | 原始 15 条全绿 | `go test ./... -count=1/20/50`，最终全绿；桩基线 15/15 FAIL 已留证 | 达标 |

## 实测数据

- 8 输入帧基准（3 次 3 秒采样，带 CPU profile）：`913.7–926.3 ns/op`，`1088 B/op`，`8 allocs/op`；无 profile 的低争用观测曾到 `629–645 ns/op`。
- 覆盖率：`88.2% of statements`（`go test ./tests -coverpkg=...`）。
- Runtime trace：`artifacts/dual_wield-trace.out`（651 KiB），调度 profile `artifacts/sched-top.txt` 中并发 worker 无残留。
- 桩基线：`artifacts/baseline-stub.log`，15 条公开用例全部 FAIL，原因均为 `not implemented`。

## 题面症状 → 根因 → 修复

1. **同帧双结算**：原桩没有状态机；实现于同一互斥区内先复制/排序输入，再过滤当前手与有效序号，只选最小有效序号结算一次。其余输入先被标记拒绝，结算后才计算一次耐力，因此不会出现两份耐力或副手偷跑。
2. **收招互不认账**：每次成功攻击只把攻击手收招设为 `windup+recovery`，当前手在该账归零前不切手；`pendingSwitch` 只在收招完成时执行切换。普通路径下另一手必须等满全部帧。强制换手是独立路径，按配置进入硬直，不修改旧手收招账。
3. **副手伤害/专属效果混用**：伤害按 `MainDamage*OffhandPercent/100` 整数计算（含溢出安全路径）；效果只取当前攻击武器自身 `Exclusive`，再叠加输入的 `GenericEffect`，不读取主手专属效果。
4. **卸装沿用旧交替序**：`UnequipMain` 把副手提升为主手，转移其收招剩余帧，重置 `Alternation` 与 `PendingSwitch`，并将当前手固定为主手。
5. **快照/并发**：所有可变状态由单把 `sync.Mutex` 保护；快照完整包含配置、武器、双手收招、硬直、交替序与统计；恢复先完整解析和校验，再一次性替换，坏快照不会留下半状态。

## 复现命令

```bash
export GOCACHE=/tmp/go-build

go test ./... -count=1
go test ./... -count=20
go test ./... -shuffle=on -count=50
go test -race ./... -count=5
go test -race ./... -shuffle=on -count=5
go test ./tests -run '^(TestAgentDualWieldSamplingEightInputSelection|TestAgentDualWieldConcurrentStability)$' -race -count=10

go test ./tests -run '^$' -bench '^BenchmarkAgentDualWieldEightInputFrame$' -benchmem -benchtime=3s -count=3 \
  -cpuprofile=artifacts/dual_wield-cpu.pprof -memprofile=artifacts/dual_wield-mem.pprof

go test ./tests \
  -run '^(TestAgentDualWieldGoalOneEightInputsSettleOnce|TestAgentDualWieldGoalTwoAlternationExactCadence|TestAgentDualWieldSamplingEightInputSelection|TestAgentDualWieldConcurrentStability|TestAgentDualWieldBoundaryMatrix)$' \
  -count=20 -trace artifacts/dual_wield-trace.out
```

证据目录：`artifacts/`，包括基线失败、最终回归、重复/随机顺序、race、采样压测、trace、CPU/mem profile、调度 profile、覆盖率和 `go vet` 日志。
