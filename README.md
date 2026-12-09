# batch67-go-rpc-stream-credit-01

- 模块路径：`gsb/batch67-go-rpc-stream-credit-01`
- 包名：`task`
- 实现文件：`rpc_stream_credit_gate.go`
- 用例目录：`tests/`

## 题面

同一条流上的信用已经用尽，调用却仍被放行，直到对端回执时才发现超发；同一条回执重复到达两次，可用额度被补了两遍，账面越用越多。流被重置后，之前发出的消息收到回执仍把额度写回，已经作废的流继续占用连接侧的预算；连接预算与流预算只拦住了一边，一条流就能把整条连接的额度吃空。流记录超过四千条后仍继续新建，旧句柄在流标识复用后还能提交消息；快照恢复失败后额度与在途数量只回滚了一半，恢复成功的瞬间旧句柄与旧代际仍被接受，重复回执与迟到的回执互相覆盖，账面在途数与实际发出的消息对不上。

目标：必须在真实并发与恢复过程中动态复现并定位，只看代码无法判断。目标一：信用与在途判定必须严格，指标是同一条流上数百路并发提交只有窗口上限条成功、连接级与流级预算同时拦截且失败不留半扣额度、重复回执只归还一次、流重置后的在途消息一律不得写回、流记录上限四千零九十六且不得越过。目标二：流重置、代际与快照恢复的时序必须完整一致，指标是旧句柄与旧代际在重置与恢复后全部失效、恢复失败时额度与在途数量逐项不变、恢复成功后在途数量与已确认数量闭合、迟到消息与重复回执的先后结果确定、单次调用 p99 不超过五毫秒。两个目标相互制约，不得为降低长尾耗时放宽信用与在途校验，也不得为提高吞吐牺牲快照一致性，两个指标必须同时达标。

## 公开接口

```go
NewRpcStreamCreditGate(cfg Config) *RpcStreamCreditGate
Config() Config
Connect(connID string) (ConnState, error)
Disconnect(connID string) (ConnState, error)
OpenStream(connID string, streamID uint32) (StreamRef, error)
Send(ref StreamRef) (MessageTicket, error)
SendBatch(ref StreamRef, count int) (TicketBatch, error)
Ack(ticket MessageTicket) (AckResult, error)
GrantStreamCredit(ref StreamRef, credits int) (StreamState, error)
GrantConnCredit(connID string, credits int) (ConnState, error)
ResetStream(ref StreamRef, code uint32) (StreamState, error)
CloseStream(ref StreamRef) (StreamState, error)
StreamStateOf(connID string, streamID uint32) (StreamState, bool)
ConnStateOf(connID string) (ConnState, bool)
Stats() GateStats
Snapshot() (GateSnapshot, error)
Restore(s GateSnapshot) error
```

导出类型还包括 `Config`、`StreamHandle`、`StreamRef`、`MessageTicket`、`StreamState`、`ConnState`、`TicketBatch`、`AckResult`、`GateStats`、`ConnSnapshot`、`StreamSnapshot`、`GateSnapshot`。导出错误值覆盖配置、连接、流标识、流表、代际与句柄、额度、在途、回执、重置、关闭与快照各失败面。

## 语义细则

1. 配置：九个字段必须全为正；初始额度不得超过对应上限；流表上限不得超过 4096；单连接流数上限不得超过流表上限；连接数上限不得超过 256。任一不满足时所有变更入口返回 `ErrBadConfig` 且不建立任何记录。新门代际为 1，新流代际为 1。
2. 连接：空白标识返回 `ErrBlankConn`，重复返回 `ErrConnExists`，超过连接上限返回 `ErrConnLimit`；新连接按 `InitialConnCredit` 播种，流数与在途数为零。断开要求该连接所有流的在途消息为零，否则返回 `ErrInFlightPending`；成功断开删除该连接及其全部流记录，之后可用同一标识重新建连并得到全新账目。
3. 开流与重开：连接必须存在，流标识必须为正，活动流重复打开返回 `ErrStreamExists`。同连接活动流数达到 `MaxStreamsPerConn` 返回 `ErrStreamLimit`；流表以（连接、流标识）去重后最多 `MaxStreamTable` 条，新增记录越界返回 `ErrStreamTableFull`。关闭或重置留下的墓碑保留槽位，重开同一流不新增槽位，流信用重置为初始值，代际沿用已推进值，序号、已确认集合与已丢弃集合继续保留。
4. 发送：引用必须匹配门代际、流代际与句柄，流不得处于重置或关闭状态。流信用、连接信用、单流在途预算与连接在途预算四项同时满足才准许入账；任一不足分别返回 `ErrCreditExhausted`、`ErrConnCreditExhausted`、`ErrInFlightLimit`、`ErrConnInFlightLimit`，且两侧额度、序号与在途计数都不得先扣。成功时两侧各扣一，序号从 1 起单调递增，票据按（连接、流标识、序号）唯一。
5. 批量发送：数量必须为正，否则返回 `ErrBadCredit`；四项预算按整批一次性判定，任一项不足时整批拒绝，额度、序号与在途计数全部不变。成功时返回连续序号的票据，并给出两侧剩余额度与在途数。
6. 回执：空白连接、未知连接、未知流分别返回 `ErrBlankConn`、`ErrConnNotFound`、`ErrUnknownStream`；流处于重置返回 `ErrStreamReset`，处于关闭返回 `ErrStreamClosed`；已确认序号返回 `ErrDuplicateAck`，被重置丢弃的序号返回 `ErrMessageStale`，从未入账的序号（含零）返回 `ErrUnknownMessage`。成功回执从在途集合移除该序号、写入已确认集合，并给流与连接各归还一单位额度；回执可以乱序到达，但同一序号只能归还一次。
7. 授信：额度必须为正，否则 `ErrBadCredit`；超过对应上限返回 `ErrCreditOverflow` 且原值不变；允许在途未清零时追加。流授信走引用校验，重置或关闭后的旧引用按代际与状态拒绝。
8. 重置：在途序号整体移入已丢弃集合，两侧额度都不归还，流代际推进，句柄作废，记录标为重置并保留重置码与表槽；之后迟到的回执一律不得写回额度。重开同一流后，旧代际引用返回 `ErrGenerationMismatch`，已丢弃序号返回 `ErrMessageStale`，已确认序号仍返回 `ErrDuplicateAck`。
9. 关闭：要求在途为零，否则 `ErrInFlightPending`；成功时流代际推进、句柄作废、记录保留表槽与序号集合。关闭与重置都只终止当前生命周期，不释放流表槽位。
10. 快照：`Snapshot` 输出带版本、配置、门代际、句柄分配水位、全部连接与流记录（含在途、已确认、已丢弃序号集合）和累计统计，连接与流按标识确定性排序。`Restore` 先做完整语义校验再整体替换：版本、配置、门代际、句柄水位、连接与流唯一性、连接归属、额度边界、序号集合互斥与严格递增、序号小于下一序号、连接与流在途上限、统计与表一致性任一不符都返回 `ErrBadSnapshot`，当前账目逐项不变。
11. 恢复成功：门代际加一，为每条流换发新句柄，活动流的流代际加一，因此恢复前的引用一律失效；在途序号保留，仍可按票据回执，因为票据只由连接、流标识与序号确定。终端流保留原代际。
12. 统计：`Stats` 给出活动连接数、流表记录数、活动流数、在途消息数，以及开流、重置、关闭、发送、回执、重复回执、迟到回执、拒绝发送与拒绝开流的累计计数；表记录数包含墓碑。

## 硬约束

- 四条额度与在途检查必须与扣减在同一步完成，失败分支不得留下半扣额度或半个在途记录。
- 同一流的并发提交只能成功到窗口与在途上限为止，重复回执不得二次归还。
- 流重置后的在途消息不得回写额度，重开不得复用旧序号与旧句柄。
- 流表上限 4096 为硬上限，关闭不释放槽位，重开不新增槽位。
- 恢复成功必须整体替换并让旧引用失效，恢复失败必须原子回滚。
- 单次调用 p99 不超过 5 毫秒，不得以放宽信用或在途校验换取更低时延。

## 运行方式

```bash
go build ./...
go vet ./...
go test ./...
```

## 用例清单（1–30）

1. TestConfigValidationRejectsBadBounds
2. TestConnectBlankDuplicateAndConnectionCap
3. TestDisconnectRequiresNoInFlight
4. TestOpenStreamStartsAtGenerationOne
5. TestOpenStreamRejectsZeroAndDuplicateIDs
6. TestOpenStreamPerConnectionLimit
7. TestStreamTableHardLimit4096
8. TestStreamTableSlotReuseAfterClose
9. TestStreamRefEpochGenerationAndHandleFencing
10. TestSendConsumesStreamAndConnCredit
11. TestSendRejectsExhaustedStreamCredit
12. TestSendRejectsExhaustedConnCreditAtomically
13. TestSendRejectsStreamInFlightLimit
14. TestSendRejectsConnInFlightLimit
15. TestSendBatchAllOrNothing
16. TestGrantStreamCreditBounds
17. TestGrantConnCreditBounds
18. TestAckReturnsCreditExactlyOnce
19. TestDuplicateAckAddsNoCredit
20. TestOutOfOrderAckAndUnknownSequence
21. TestResetRejectsLateAcksWithoutCredit
22. TestResetInvalidatesHandleAndGeneration
23. TestReopenAfterResetStartsFreshCreditAndKeepsSeq
24. TestCloseStreamRequiresNoInFlightAndAdvancesGeneration
25. TestConcurrent256SameStreamOnlyWindowSucceeds
26. TestConcurrentMixedStreamsRespectBothBudgets
27. TestSnapshotRoundTripPreservesLedger
28. TestRestoreAdvancesEpochAndRejectsOldRefs
29. TestRestoreFailureAtomicRollback
30. TestDualObjectiveStrictCreditUnderLatencyBudget
