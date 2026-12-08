# 暴击熵补偿 — 运行期验证说明（uid74345 / batch67-go-game-dev-19）

实现文件：`critical_hit_entropy.go`（包 `task`，模块 `gsb/batch67-go-game-dev-19`，零外部依赖，Go 1.23）。

## 修复的七类缺陷与对应回归

| 题面缺陷 | 实现语义 | 回归测试 |
| --- | --- | --- |
| 未触发只按基础概率重抽、保底不强制 | 攻击者维度 `entropy/pity` 逐步推进；`rate=min(100, Base+entropy)`；进入判定时 `pity>=PityCount` 即 `Forced`，暴击后清零 | `verify/acceptance_test.go::TestForcedAccuracyMatrix`、`TestSkillSwitchCarriesPityAndEntropy`、`TestRandomizedForcedInterleaving` |
| 免疫目标把熵补偿清零 | 免疫只把 `Bonus` 置 0；暴击/非暴的熵与保底转移照常提交，`Stats.Immune` 计数 | `TestImmuneTargetStillAdvancesState`（含免疫目标被强制暴击） |
| 超封顶暴击段仍享受增伤 | 每技能 `critSegments` 预算；超出 `MaxCritSegmentsPerSkill` 的判定仍为 `Crit=true` 但 `Capped=true、Bonus=0`；增伤百分比再受 `CritBonusCapPercent` 封顶 | `TestCapReconciliation64`、`TestEndSkillReopensSequenceAndBudgetWindow` |
| 同一命中序号重复提交重新抽取 | 会话内 `target+"\0"+seq`  resolved 缓存；重放先于序号检查命中即原样返回，计 `Duplicates`，不掷骰/不推进/不计步 | `TestDuplicateSubmissionIsIdempotent`、根包 `zz_crit_step_trace_test.go::TestCriticalStepReplaysAndRejectionsAreFree` |
| 多段技能熵补偿互相覆盖 | `entropy/pity` 挂在攻击者记录上，技能会话只存序号游标、段预算与去重缓存 | 差分矩阵 19 配置 × 多脚本 |
| 连续打击段数与伤害对不上 | 段预算计数与 `Bonus/Damage` 同一临界区提交；64 段对账 `EndSkill=10 / Bonus=500 / Damage=6900` | `TestCapReconciliation64` |
| 技能切换后熵值与保底不沿用 | `EndSkill` 仅删除该技能会话并 `Stats.Skills++`，不重置攻击者计数；新技能名天然新会话 | `TestSkillSwitchCarriesPityAndEntropy`、根包 `TestCriticalStepTraceIsCumulativeAcrossSkills` |

## 两个硬阈值的验收方式

- **目标一（步数 ≤128 / 单段常数步）**：每一个“有效新段”在同一把互斥锁内计两个常数相位步（roll/派生 1 步 + commit 1 步）；重复与拒绝 0 步。运行期钩子 `(*CriticalHitEntropy).StepTraceCount() uint64`。
  - 根包白盒测试 `zz_crit_step_trace_test.go::TestCriticalStepBudget64`：6 场景（default、all-crit-cap10、pity-only-p2、tight-cap1、edge-negative、zero-config）各 64 段，日志输出 `RUNTIME_STEP_COUNT ... steps=128`，断言 `delta==128==2*64`。
  - `TestCriticalStepConstantAcrossBatchSizes`：n=1/2/64/256/1024 断言 `steps==2n`，证明无随历史增长的扫描。
  - `TestCriticalStepImmuneSegmentsStillMetered`：64 段全部命中免疫目标，仍精确计 128 步、`Immune=Strikes=NonCrits=64`、pity 推进到 64，钉死“不得跳过免疫状态推进来减少步数”。
  - `verify` 层 `TestStepBudget64` / `TestStepConstantAcrossBatchSizes` 经独立运行器 `verify.StepBudgetScenarios` 复核。
  - 并发不变量：`StepTraceCount()==2*Stats.Strikes`（`TestConcurrentMixedStress`）。
- **目标二（强制准确率 100%、状态误差 0）**：
  - `TestForcedAccuracyMatrix`：PityCount=1..8 各 4000 段（共 32000 判定），Base/Step/MaxEnt 全 0 使暴击只可能来自保底；测试内联逐步重算进入保底、强制谓词与推进后的 `Pity/Entropy/Crit`，断言全部一致（`stateErrors=0`、`accuracy=1.0`）。
  - `verify.Oracle`（`verify/oracle.go`）是按契约独立手写的逐步预言机；`verify/script.go` 的生成器混合正常递增、精确重放、陈旧/缺口序号、畸形/未知实体、极端伤害、免疫切换与 EndSkill  churn，`TestDifferentialSampling`（19 配置 × 3 种子 × 2500 事件）与 `TestDifferentialLargeScript`（20000 事件）逐操作比较 error、`CritResult`、`EntropyOf/PityOf`、`Stats` 八项、`StepTraceCount`，0 差异。
  - 独立 roll 交叉：`TestRollSampling` 100k 身份同时校验范围、重复稳定、与 `OracleRoll` 完全一致、桶分布宽松均匀（实测 min≈917/max≈1076，归档参照 921/1062）。
  - 快照：`TestSnapshotRoundTripContinuation`（快照→恢复→同一后续脚本双向 DeepEqual）、`TestRestoreRejectsMalformedSnapshot`（空/坏 JSON/magic/version/空白/重复 ID/随机字节共 30+ 载荷，全部 `ErrBadSnapshot` 且 live 状态不变）。

## 并发与边界

- 全部状态变更在单个 `sync.Mutex` 临界区内，无嵌套锁、无锁内 channel 等待；`RollValue` 为无锁纯函数。
- `TestConcurrentMixedStress`：16 worker × 400 轮，worker 私有单调序列 + 共享命中重放风暴 + 免疫 toggle + EndSkill churn，0 panic / 0 意外错误，步不变量成立。
- `TestConcurrentSnapshotInterleave`：8 worker 打击与 300 次 Snapshot/Restore 交错，`-race` 干净。
- `verify/cmd/critaudit` 的 `RunSoak` 带 panic 恢复计数、看门狗死锁检测、goroutine/heap 前后采样；脚本另跑 20s × 16 worker 全量 soak。
- 边界：空值/纯空白 ID、HitSeq 0/负/越界、`BaseDamage<=0`、重复注册、未知攻击者/目标、乱序序号、`MaxInt` 与 `2^62` 溢出（饱和算术，无负值/无 panic）、快照坏载荷。
- Fuzz：`FuzzRestoreRobustness`、`FuzzStrikeNoPanic`（默认 `go test ./...` 只跑种子语料；`scripts/run_verification.sh` 显式各深挖 20s/10s）。

## 复现命令

```bash
cd /home/admin/feedback/uid74345
export GOCACHE=/tmp/gsb-crit-gocache-74345 GOPATH=/tmp/gsb-crit-gopath-74345

go test ./... -count=1                      # 官方 15 用例 + 根步测 + verify 23 用例
go test -race ./... -count=1                # 竞态检测
go test ./tests/ -count=20                  # 官方用例重复稳定性
go test . -run TestCriticalStep -v         # 目标一运行期计数
go test ./verify/ -v                        # 目标二差分/矩阵/对账/采样/并发
go test ./verify/ -fuzz=FuzzRestoreRobustness -fuzztime=20s
go test ./verify/ -bench=. -run='^$' -benchtime=1s

bash scripts/run_verification.sh 20 1       # 全量流水线，日志在 artifacts/verification-current/logs
```

全量门禁 CLI（脚本第 12 步等价命令）：

```bash
go build -o /tmp/critaudit-74345-new ./verify/cmd/critaudit
/tmp/critaudit-74345-new -events=200000 -seeds=12 -adv-events=2000 -adv-seeds=3 \
  -forced-cases=32000 -roll-samples=100000 -soak=20s -soak-workers=16 \
  -report=artifacts/verification-current/audit-report.json \
  -cpuprofile=artifacts/verification-current/prof/audit-cpu.prof \
  -memprofile=artifacts/verification-current/prof/audit-heap.prof \
  -mutexprofile=artifacts/verification-current/prof/audit-mutex.prof \
  -trace=artifacts/verification-current/prof/audit-trace.out
# 成功末行：AUDIT_RESULT=PASS / GATE_OK
```

## 证据位置

- `artifacts/verification-current/logs/`：流水线每步原始日志（00-gofmt … 14-cross-reference）。
- `artifacts/verification-current/audit-report.json`：六段门禁结构化结果。
- `artifacts/verification-current/prof/`：CPU/heap/mutex profile 与 trace。
- `artifacts/verification/`：更早一轮会话的历史证据（只读参照，非本轮产物），其中 `audit-report.json` 记录 199992 差分 0 mismatch、6 场景各 128 步、forced 7308/7308、cap 6900/500、100k 桶 921–1062、20s soak 4568 万 op 无异常。
- 本轮另与机器上残留的上一轮参考草稿 `/tmp/che-ref/critical_hit_entropy.go` 做过 19 配置 × 6 种子 × 6000 事件 = 696,841 操作逐事件 DeepEqual，0 差异（驱动 `/tmp/che-cross`，日志见 `logs/14-cross-reference.log`）。
