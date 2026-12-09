# batch67-go-cluster-rate-budget-01

- 模块路径：`gsb/batch67-go-cluster-rate-budget-01`
- 包名：`task`
- 实现文件：`cluster_rate_budget.go`
- 核心类型：`ClusterRateBudget`
- 用例目录：`tests/`

## 题面

窗口切换的那一秒，集群总额度像是被重新灌满，实际放行的请求比配置多出一截，账面上却显示还有余量；退款申请在窗口切换后才被处理，钱被记到了新窗口，随后同一秒里多放行了一批请求。看板上每个调用方都显示还剩大半额度，集群侧却开始整片拒绝；窗口推进之后，单个调用方的用量清零了，集群总量却还停在上一窗口的累计值。恢复之后用量超过上限的条目被原样接受，部分扣减失败时用量已经涨上去却查不到对应的放行记录；并发高峰时总量统计和逐项用量对不上，退款丢了也看不出来。

目标：让集群与单调用方的额度在窗口滚动、退款、单项重置与恢复之间始终对得上。目标一：额度判定的正确性，集群总放行数不得超过集群上限、单项放行数不得超过单项上限、失败的申请不得留下任何扣减、退款只能落在原窗口且重复退款必须被拒绝、恢复时用量超过上限或窗口矛盾的快照必须整体拒绝，验收口径是超放行次数与额度漂移量均为零。目标二：决策吞吐与长尾的硬指标，单机每秒不少于一百万次决策、单次决策的长尾不超过一毫秒、并发下总量统计与逐项用量之和必须严格相等；不得为了压低长尾把集群校验或窗口校验省掉。两个目标互相制约，不得为提高吞吐放宽额度校验，也不得为追求一致把窗口推进变成全局停顿。

## 关键方法

```go
NewClusterRateBudget(cfg Config) *ClusterRateBudget
Config() Config
Configure(cfg Config) error
Allow(key string) (Grant, error)
AllowN(key string, n int64) (Grant, error)
Refund(grant Grant) error
Advance() (uint64, error)
ResetKey(key string) error
ClusterState() ClusterState
Lookup(key string) (KeyState, bool)
Stats() Stats
Window() uint64
SetClock(now time.Time) error
Snapshot() ([]byte, error)
Restore(data []byte) error
```

## 行为要求

1. 构造后位于窗口 `1`，时钟停在 Unix 纪元，两层用量为零。`Config` 中为零或越界的字段被折到最近的合法值，构造函数永远返回可用对象。
2. 窗口序号为 `now 相对构造时刻的时长 / 窗口长度 + 1`。任何会读写用量的入口（`Allow`、`AllowN`、`Refund`、`Advance`、`Configure`）先做一次惰性滚动：目标窗口大于当前窗口时，两层用量清零、全部未结清凭证作废、窗口推进，`Advancements` 加一。
3. `Allow(key)` 等价于 `AllowN(key, 1)`。`key` 为空或 `n <= 0` 返回 `ErrInvalidArgument`，不计入决策数。首次出现的键在额度判定前登记（上限 `MaxKeys`，超出返回 `ErrKeyTableFull`），因此被拒绝的键同样出现在键表里、用量为零。
4. `AllowN` 的判定顺序固定：先键额度、再集群额度、最后一次性提交。任一层次不足则整次拒绝（`ErrKeyBudget` 或 `ErrClusterBudget`），两层用量都不变；成功时两层用量同时增加、`Seq` 发号、凭证登记为未结清，返回的 `Grant` 带上两层用量与集群余量。
5. `Grant` 的 `Window` 是发号窗口、`Seq` 唯一。`Refund` 只接受原窗口、未结清、金额与键都吻合的凭证：窗口不符返回 `ErrStaleWindow`，已结清返回 `ErrAlreadyRefunded`，从未发号或已被窗口滚动、`ResetKey` 清掉的返回 `ErrUnknownGrant`，金额非正或键为空返回 `ErrInvalidArgument`。失败计入 `RejectedRefunds` 且不改变用量；成功后两层用量同时减少（不低于零），凭证转为已结清。
6. `ClusterState` 报告集群层的已用与余量（等于集群上限减集群已用），不是任何一个键的余量；`Saturated` 表示集群已用达到上限。
7. `Advance` 强制把窗口推进到当前时钟窗口与 `当前窗口 + 1` 的较大者，并重置两层用量、作废未结清凭证；返回新窗口。推进后已用为零，旧凭证退款返回 `ErrStaleWindow`。
8. `ResetKey` 把该键已用清零并把这份额度还给集群层，同时作废该键的未结清凭证；未知键返回 `ErrKeyMissing`。`Configure` 只接受不会低于当前已用量的上下限，否则返回 `ErrInvalidArgument` 且不改变任何字段。
9. `Stats` 的 `Allowed + Denied == Decisions`，`DeniedKeyBudget + DeniedCluster == Denied`，`RefundedAmount` 等于各键 `Refunded` 之和，`Outstanding` 在读取时按未结清凭证数量计算。
10. `Snapshot` 输出 `ClusterSnapshot` 的 JSON：`Magic` 为 `SnapshotMagic`、`Version` 为 `SnapshotVersion`，另含窗口、两层用量、上限、时钟、按标识升序的键记录、按序号升序的未结清凭证与计数。成功后 `SnapshotSaves` 加一。
11. `Restore` 先整体校验再原子替换，任一项不满足均返回 `ErrBadSnapshot` 且不改动任何状态（`SnapshotFailures` 加一）：载荷为空或不是快照对象；`Magic`/`Version` 不符；窗口为零或与 `Stats.Window` 不符；集群上限或键上限非正；集群已用为负或超过集群上限；键标识为空或重复、键已用为负或超过键上限、键窗口大于快照窗口；各键已用之和与集群已用不符；未结清凭证的序号为零或重复、指向未定义键、金额非正、窗口与快照窗口不符；键数超过 `MaxKeys`；`Allowed + Denied` 与 `Decisions` 不符；各键 `Refunded` 之和与 `RefundedAmount` 不符。
12. 恢复是一次精确回滚：窗口、两层用量、键表、未结清凭证与计数全部按快照还原，不推进窗口；恢复成功后 `SnapshotRestores` 在装回的快照计数之上加一。恢复前发出的凭证若仍在快照的未结清表里，恢复后依然可以退款。
13. 桩实现中所有业务方法返回 `errNotImplemented`；`Config`、`ClusterState`、`Lookup`、`Stats`、`Window` 返回当前字段。桩不发布任何部分状态。

## 15 条用例清单

每条用例自行构造账本，不依赖其他用例的执行顺序。

1. `TestAllowChargesKeyAndCluster`：单次放行同时记账两层、窗口一致、账面余量与键表正确、两次放行后未结清为两条。
2. `TestAllowNRejectsNonPositiveAmounts`：零、负数量与空键被拒绝，且不登记键、不计入决策数。
3. `TestAllowNPartialFailureLeavesUsageUntouched`：键额度不足时整次拒绝且不留半扣，随后恰好补齐成功。
4. `TestClusterBudgetRejectsAcrossKeys`：集群额度跨键生效，被拒绝的键仍登记为零用量，最后一单位放行后集群饱和。
5. `TestClusterStateReportsClusterRemaining`：两个键各用三单位后集群余量为四而不是七（针对把单键余量当成集群余量）。
6. `TestKeyLimitIsEnforcedPerKey`：单键上限只约束该键，其他键不受影响，首个超额请求也不留用量。
7. `TestRefundRestoresBothBudgets`：退款同时归还两层，重复退款报已结清且不再扣减。
8. `TestRefundAfterWindowRollIsRejected`：窗口滚动后旧凭证退款被拒，且新窗口没有因此多出额度。
9. `TestAdvanceResetsKeyAndClusterUsage`：窗口推进同时清零两层，推进后整份集群额度重新可用。
10. `TestResetKeyReturnsUsageToCluster`：单项重置把额度还给集群，旧凭证随之作废且不会被二次归还。
11. `TestConcurrentAllowNeverOverAdmits`：二十路并发一千次申请恰好放行集群上限五百次，其余全部为集群拒绝，逐项用量之和严格等于集群用量。
12. `TestConcurrentRefundConservesBudget`：十路并发放行后立即退款，最终两层用量归零、放行数与退款数严格相等。
13. `TestSnapshotRestoreRoundTrip`：合法快照往返后窗口、两层用量、键表、未结清凭证与计数一致，恢复后的凭证仍可退款（擦边：只构造合法快照，不触发校验失败）。
14. `TestRestoreRejectsInconsistentSnapshot`：键用量超限、集群用量超限、重复键、键窗口超前、封印不符、截断与空载荷全部整次拒绝，拒绝后目标账面不变，随后合法快照仍可恢复。
15. `TestAllowStaysInsideTheLatencyBudget`：两万次决策的 p99 不超过一毫秒、总耗时留在吞吐预算内，且每一单位都被准确记账。

## 运行

```bash
cd "/mnt/d/CC-领域专项/工作区/batch67-go-new/batch67-go-cluster-rate-budget-01"
go test ./... -count=1 -v
```

桩状态下 15 条用例全部失败，0 通过，0 跳过；实现完成后 15 条用例应全部通过。
