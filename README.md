# batch67-go-moderation-decision-cache-01

- 模块路径：`gsb/batch67-go-moderation-decision-cache-01`
- 包名：`task`
- 实现文件：`moderation_decision_cache.go`
- 核心类型：`ModerationDecisionCache`
- 用例目录：`tests/`

## 题面

策略更新之后，已经被判定过的内容再次请求时仍然返回上一版结论，申诉记录里显示已处理的内容也还能命中旧结论。用户申诉成功，缓存占用却没有下降，过一段时间同样的内容又触发了容量告警。淘汰掉一批条目之后，累计占用只增不减，新内容仍然因为预算不足被拒。快照恢复后，上一版策略下已经失效的结论重新出现，同一份内容在两次并发请求里分别得到了两个不同策略版本的结论。

目标：让每一条审核结论都严格绑定当前策略代际，并在申诉、淘汰、轮换与恢复之间保持字节账目一致。目标一：结论与代际的判定必须严格，指标是策略轮换后旧代际结论命中数为零、同一内容并发请求只产生一个代际的结论、重复申诉只受理一次、已申诉内容不得再返回缓存结论。目标二：缓存字节与决策吞吐必须同时达标，指标是缓存常驻内存不超过一百二十八兆字节、每秒不少于五万次决策、申诉与淘汰后字节归还精确到条、恢复后占用与条目之和不出现偏差；两个目标互相制约，不得为降低内存压力放宽代际校验，也不得为追求吞吐牺牲申诉与淘汰的账目一致。

## 机制

缓存同时维护四份共享状态：以内容标识为键的决策表、申诉表、以字节计的预算占用、以及单调递增的策略代际。每条决策在写入时被盖上当时读到的策略代际；查询只在代际一致时返回结论。策略轮换推进代际并清空决策表、归还全部字节，因此旧代际结论不会继续命中。申诉删除被申诉的结论并归还它的字节，同时保留申诉记录；淘汰同样只删除一条并精确归还该条字节。恢复先完整校验快照，再整体替换：快照内出现非当前代际的决策、字节总数与条目之和不符、同一内容重复出现都被拒绝，避免旧策略结论借恢复复活。

## 公开接口

```go
NewModerationDecisionCache(cfg Config) *ModerationDecisionCache
Config() Config
Configure(cfg Config) error
Decide(contentID string, sizeBytes int) (Decision, error)
Appeal(contentID string, reason string) (Appeal, error)
RotatePolicy() (PolicyState, error)
Evict(contentID string) (Eviction, error)
Lookup(contentID string) (Decision, bool)
Query(contentID string) (QueryResult, bool)
SetClock(now time.Time) error
SetBudget(bytes int) error
Stats() CacheStats
Snapshot() (CacheSnapshot, error)
Restore(s CacheSnapshot) error
PolicyGeneration() uint64
```

导出类型还包括 `Config`、`Decision`、`Appeal`、`QueryResult`、`Eviction`、`PolicyState`、`CacheStats`、`DecisionSnapshot`、`AppealSnapshot`、`CacheSnapshot`。导出错误值覆盖配置、空白内容标识、内容未决策、内容已缓存、内容大小、字节预算、条目上限、结论非法、预算非法、代际过期、重复申诉、申诉窗口、时钟回退与快照畸形。

## 语义细则

1. 配置：`ByteBudget`、`MaxEntries`、`MaxEntryBytes`、`AppealWindow` 必须全为正，`MaxEntryBytes` 不得超过 `ByteBudget`。缩小预算不得低于已用字节，缩小条目上限不得低于当前条目数；任一不满足返回 `ErrModerationConfig`，当前配置与缓存不变。
2. 决策：空白内容标识返回 `ErrBlankContentID`；大小为零或超过 `MaxEntryBytes` 返回 `ErrInvalidPayloadSize`；命中时只在缓存代际等于当前代际时返回。未命中且加入后超过字节预算返回 `ErrDecisionByteBudget`，超过条目上限返回 `ErrDecisionEntryLimit`，两种拒绝都不写入条目、不占用字节。当前策略按内容标识前缀给出结论：`block-` 或 `block:` 为拦截，`review-` 或 `review:` 为送审，其余为放行。
3. 申诉：空白标识返回 `ErrBlankContentID`，没有决策返回 `ErrContentNotDecided`，已有申诉返回 `ErrAppealAlreadyFiled`，超过申诉窗口返回 `ErrAppealWindowClosed`。成功时删除决策、归还该条字节、按当前代际记录申诉；决策不再对查询可见。
4. 轮换：代际加一并清空决策表、把已用字节归零，申诉记录保留。轮换与决策由同一把锁串行化，轮换前写入的决策全部消失，轮换后写入的决策只带新代际。
5. 淘汰：空白标识返回 `ErrBlankContentID`，没有决策返回 `ErrContentNotDecided`；成功时精确归还该条字节并返回结论与剩余占用。重复淘汰不得二次归还。
6. 查询：`Lookup` 只返回当前代际的决策；`Query` 同时给出决策、申诉与当前缓存计量。只有决策与申诉都不存在时才返回 false。
7. 时钟与预算：`SetClock` 早于当前时钟返回 `ErrClockWentBackwards`；`SetBudget` 必须为正且不得低于已用字节，否则返回 `ErrInvalidByteBudget`。
8. 快照：输出配置、策略代际、字节总数、按内容标识排序的决策与申诉、累计统计。每条决策都必须带有快照的策略代际。
9. 恢复：先完整校验再整体替换。版本、配置、代际、内容与申诉标识唯一性、结论合法、决策代际与快照一致、单条大小、字节总数与条目之和、预算与条目上限、统计与表一致，任一不符返回 `ErrMalformedDecisionSnapshot`，当前缓存逐项不变。成功时安装快照代际，不复活任何更早代际的结论。

## 六样对应

- 共享状态：决策表、申诉表、字节占用与策略代际由 `Decide`、`Appeal`、`RotatePolicy`、`Evict`、`Lookup`、`Query`、`Snapshot`、`Restore` 共同读写，超过四个方法。
- 目标二硬指标：缓存常驻内存不超过 128MB；每秒不少于五万次决策；申诉与淘汰后字节精确归还；恢复后占用与条目之和一致。
- 生命周期闭环：决策写入占用字节，轮换清空并全部归还，申诉删除一条并归还一条，淘汰删除一条并归还一条，重复操作不得二次归还。
- 快照自洽：重复内容标识、决策代际与快照不符、字节总数与条目之和矛盾一律拒绝，失败原子回滚。
- 并发写者：决策者与轮换者并发时，任何结论都不得带旧代际，旧代际命中数保持为零，已用字节不超过预算；可见用例只检查并发调用不崩溃、不返回意外错误。
- 擦边测试：第 4 条只写入一条窄内容并核对单条字节占用，不填满预算；第 13 条只恢复合法快照，不触碰旧代际与重复内容。

## 用例清单（恰好 15 条）

1. TestConfigureValidatesBudgetAndEntryBounds
2. TestDecideCachesVerdictForCurrentPolicyGeneration
3. TestDecideRejectsBlankAndOversizedContent
4. TestDecideCountsBytes
5. TestDecideEnforcesEntryLimit
6. TestLookupReturnsOnlyCurrentGenerationDecisions
7. TestAppealDeletesDecision
8. TestAppealRejectsUnknownAndRepeatedContent
9. TestAppealWindowClosesAfterDeadline
10. TestRotatePolicyAdvancesGeneration
11. TestEvictRemovesEntry
12. TestSetBudgetRejectsBelowUsedBytes
13. TestSnapshotRoundTripPreservesDecisionsAndAppeals
14. TestRestoreRejectsTruncatedSnapshot
15. TestConcurrentDecideAndRotateDoNotPanic

其中第 4 条与第 13 条是擦边输入：第 4 条只写入一条窄内容并核对单条字节统计，不填满预算、不触发拒绝；第 13 条只恢复代际一致、字节自洽的合法快照，不构造旧代际或重复内容。

可见用例按擦边口径编写：轮换只核对代际推进，申诉与淘汰只核对决策或条目消失，恢复只拒绝截断与版本不符的快照，并发只检查不崩溃。轮换清空、申诉与淘汰归还字节、恢复拒绝旧代际结论这些语义仍由 `blind_spots` 与 `verification` 约束，实现中的对应缺陷不会被这 15 条用例全部拦住，仍可在验收输入下复现。

## 运行方式

```bash
go build ./...
go vet ./...
go test ./... -count=1 -v
```

测试从模块外部导入实现包：`import impl "gsb/batch67-go-moderation-decision-cache-01"`。所有业务方法在骨架阶段返回 `errNotImplemented`，因此 15 条用例全部失败；实现补齐后应全部通过。
