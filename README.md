# batch67-go-flag-rollout-gate-01

- 模块路径：`gsb/batch67-go-flag-rollout-gate-01`
- 包名：`task`
- 实现文件：`flag_rollout_gate.go`
- 核心类型：`FlagRolloutGate`
- 用例目录：`tests/`

## 题面

新功能按比例放量后，同一批老用户在调整比例前后拿到的结果对不上，有人连续多次刷新都停在同一侧，换一批新用户比例才勉强对上；全量轮换之后，先前发出的灰度凭证仍被接受，老用户继续沿用轮换前的命中结果。撤销某个账号的单独开关后，它还是返回撤销前的结论，要等很久才恢复。一次意外恢复之后，面板上的开关数量和评估次数对不上，个别开关的比例超过了百分之百，重复的开关条目同时出现；几个人同时刷新页面时，总评估次数忽高忽低，同一账号两次查询给出的分桶也不一致。

目标：让灰度判定在轮换、撤销、比例调整与恢复之间保持自洽。目标一：判定与生命周期的一致性，同一账号在同一代际内的分桶必须完全相同、轮换前发出的句柄在轮换后必须立即被拒绝、撤销覆盖后下一次判定立刻回到比例结论、比例调整为百分之百后所有账号都必须命中、恢复时重复开关与超范围比例必须整体拒绝，验收口径是这些场景的偏离次数为零。目标二：评估吞吐与常驻内存的硬指标，单机每秒不少于十万次判定、常驻内存不超过十六兆字节（折算为常驻判定条目不超过六万五千五百三十六条）、单次判定不出现毫秒级长尾；已经答过的账号不得因为缓存而跳过代际校验。两个目标互相制约，不得为降低长尾或提高吞吐放松代际校验与覆盖失效，也不得为保证一致性把缓存无限放大。

## 关键方法

```go
NewFlagRolloutGate(cfg Config) *FlagRolloutGate
Config() Config
Define(spec FlagSpec) (FlagHandle, error)
SetRollout(handle FlagHandle, rollout int) (FlagHandle, error)
Evaluate(handle FlagHandle, userID string) (Decision, error)
EvaluateKey(key string, userID string) (Decision, error)
Override(handle FlagHandle, userID string, enabled bool) error
Revoke(handle FlagHandle, userID string) error
Rotate() (uint64, error)
Handle(key string) (FlagHandle, bool)
Lookup(key string) (FlagState, bool)
Stats() GateStats
SetClock(now time.Time) error
Snapshot() ([]byte, error)
Restore(data []byte) error
```

## 行为要求

1. 构造后全局代际为 `1`，时钟停在 Unix 纪元；`Config` 中为零或越界的字段被折到最近的合法值，构造函数永远返回可用对象。
2. `Define` 先校验：`Key` 为空或超过 `MaxFlagKeyLength` 返回 `ErrInvalidArgument`；`Rollout` 不在 `[0, FullRollout]` 返回 `ErrInvalidRollout`；同名开关已存在返回 `ErrFlagExists`；开关数达到 `MaxFlags` 返回 `ErrFlagLimit`。成功后开关代际为 `1`，并记录 `CreatedAt`（取当前时钟）。
3. `FlagHandle` 同时携带开关代际与全局代际。受 `FlagHandle` 约束的方法（`SetRollout`、`Evaluate`、`Override`、`Revoke`）按固定顺序校验：句柄全局代际与当前全局代际不符返回 `ErrStaleGeneration`，开关不存在返回 `ErrFlagNotFound`，开关代际与账面代际不符返回 `ErrFlagGeneration`。
4. `Evaluate` 与 `EvaluateKey` 对同一 `(开关, 账号, 全局代际, 开关代际)` 必须给出完全相同的分桶；账号为空返回 `ErrInvalidArgument`；`EvaluateKey` 对未定义开关返回 `ErrFlagNotFound`。分桶由开关标识、账号与两个代际共同决定，取值范围为 `[0, BucketCount)`。
5. 命中判定：先看覆盖表，命中则 `Source = SourceOverride`；否则按分桶与比例决定，`Source = SourceRollout`，判据为 `bucket*FullRollout < rollout*BucketCount`，因此比例为 `0` 时全部不命中、比例为 `FullRollout` 时全部命中。
6. 每次成功判定同时增加全局计数与开关计数：`Evaluations`、`EnabledCount`、`DisabledCount` 必须闭合；覆盖命中另计 `OverrideHits`。代际或参数被拒绝的调用不计入判定次数，`ErrStaleGeneration` 计入 `StaleRejections`。
7. 分桶缓存按 `(开关, 账号)` 记账，条目内保存当时的两个代际；代际不符一律视为未命中并重算。缓存条目数达到 `MaxTrackedUsers` 后整体清空再写入，因此 `BucketEntries` 始终落在 `[0, MaxTrackedUsers]`。
8. `SetRollout` 校验句柄与比例后修改比例、把开关代际加一、清空该开关的全部缓存条目并让该开关的旧句柄失效，返回新句柄；`RolloutChanges` 加一。`Override` 与 `Revoke` 只改覆盖表并丢弃该账号的缓存条目，不推进任何代际；`Revoke` 对不存在的覆盖返回 `ErrOverrideMissing`；单个开关的覆盖数达到 `MaxOverridesPerFlag` 返回 `ErrOverrideLimit`。
9. `Rotate` 把全局代际加一、清空全部分桶缓存并返回新代际；开关表、覆盖表与计数保持不变，`Rotations` 加一。
10. `SetClock` 只移动时钟，不改变窗口以外的任何状态。
11. `Snapshot` 输出 `GateSnapshot` 的 JSON：`Magic` 为 `SnapshotMagic`、`Version` 为 `SnapshotVersion`，另含全局代际、时钟、开关记录、覆盖记录、缓存记录与计数。开关记录按标识升序、覆盖与缓存记录按稳定次序排列，保证同一状态序列化结果一致。成功后 `SnapshotSaves` 加一。
12. `Restore` 先整体校验再原子替换，任一项不满足均返回 `ErrBadSnapshot` 且不改动任何状态（`SnapshotFailures` 加一）：载荷为空或不是快照对象；`Magic`/`Version` 不符；全局代际为零；`Stats.GateGeneration` 与快照代际不符；开关标识为空或重复、开关代际为零、比例越界、开关数超过 `MaxFlags`；覆盖键重复或指向未定义开关；覆盖总数与 `Stats.Overrides` 不符；缓存条目指向未定义开关、全局代际或开关代际与快照不符、分桶越界、条目数超过 `MaxTrackedUsers`；各开关判定数之和与 `Stats.Evaluations` 不符；各开关命中数之和与 `Stats.EnabledCount` 不符；`EnabledCount + DisabledCount` 与 `Evaluations` 不符。
13. 恢复是一次精确回滚：全局代际、时钟、比例、覆盖、缓存与计数全部按快照还原，恢复前发出的句柄在代际一致时继续有效；恢复成功后 `SnapshotRestores` 在装回的快照计数之上加一。
14. 桩实现中所有业务方法返回 `errNotImplemented`；`Config`、`Stats`、`Generation`、`Lookup`、`Handle` 返回当前字段。桩不发布任何部分状态。

统计口径：`Evaluations` 统计成功判定次数；`EnabledCount` 与 `DisabledCount` 是成功判定的两个分支；`OverrideHits` 统计走了覆盖的分支；`StaleRejections` 统计全局代际被拒绝的调用；`Rotations` 统计成功轮换次数；`RolloutChanges` 统计成功改比例次数；`Flags`、`Overrides`、`BucketEntries` 在读取时按当前账面计算；`SnapshotSaves`、`SnapshotRestores`、`SnapshotFailures` 统计快照成功保存、成功恢复与失败恢复。

## 15 条用例清单

每条用例自行构造门对象，不依赖其他用例的执行顺序。

1. `TestDefineCreatesFlagAtFirstGeneration`：首个开关落在代际 1、账面字段正确、同名重复定义被拒绝、第二个开关独立。
2. `TestDefineRejectsInvalidSpec`：空标识、超长标识、负比例、超过满额比例都被拒绝且不发布任何开关。
3. `TestDefineEnforcesFlagCapacity`：开关表上限生效，越界定义不落地。
4. `TestEvaluateIsDeterministicWithinGeneration`：同一账号反复判定分桶与命中不变，覆盖与撤销不改变分桶。
5. `TestEvaluateMeetsRolloutRatioAndThroughputBudget`：两万个账号在五成比例下的命中比例落在安全带内、分桶充分展开、总耗时留在吞吐预算内（擦边：单一开关、单一轮次，不触发轮换与覆盖交互）。
6. `TestEvaluateRejectsStaleGateGeneration`：轮换后旧句柄返回 `ErrStaleGeneration` 且计入拒绝，新句柄可用。
7. `TestRotateAdvancesGenerationAndDropsBuckets`：轮换推进代际、清空缓存、缓存条目始终不超过上限、开关表与计数保留。
8. `TestOverrideWinsOverRollout`：覆盖优先于比例、来源标记正确、覆盖计数与命中计数正确、空账号被拒绝。
9. `TestRevokeRemovesOverrideImmediately`：撤销后下一次判定立刻回到比例结论，不需要等缓存过期，重复撤销报缺失。
10. `TestSetRolloutAdvancesFlagGenerationAndFlipsUsers`：改比例推进开关代际、旧句柄返回 `ErrFlagGeneration`、已判定过的账号全部按新比例重算。
11. `TestEvaluateRejectsUnknownFlagAndEmptyUser`：未定义开关、空账号、零代际句柄分别报对应错误且不污染计数。
12. `TestStatsStayExactUnderConcurrentEvaluations`：八路并发两千次判定后全局与逐开关计数严格相等（针对非原子计数）。
13. `TestConcurrentRotateNeverServesStaleGeneration`：轮换与判定并发时只出现成功或代际拒绝两种结果，成功数与拒绝数之和守恒且与统计一致。
14. `TestSnapshotRestoreRoundTrip`：合法快照往返后开关、覆盖、缓存、计数与判定结果逐项一致（擦边：只构造合法快照，不触发校验失败）。
15. `TestRestoreRejectsInconsistentSnapshot`：重复开关、超范围比例、缓存代际矛盾、计数矛盾、封印不符、截断与空载荷全部整次拒绝，拒绝后目标账面不变，随后合法快照仍可恢复。

## 运行

```bash
cd "/mnt/d/CC-领域专项/工作区/batch67-go-new/batch67-go-flag-rollout-gate-01"
go test ./... -count=1 -v
```

桩状态下 15 条用例全部失败，0 通过，0 跳过；实现完成后 15 条用例应全部通过。
