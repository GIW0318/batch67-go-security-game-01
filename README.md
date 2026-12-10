# batch67-go-span-export-queue-01

- 模块路径：`gsb/batch67-go-span-export-queue-01`
- 包名：`task`
- 实现文件：`span_export_queue.go`
- 核心类型：`SpanExportQueue`
- 用例目录：`tests/`

## 题面

高峰时段进程占用持续上涨，队列里的跨度条数并不算多；批次确认之后容量迟迟不回来，新的跨度仍然被拒绝入队。被主动丢弃的跨度在计数里出现了两次，过一会儿又能在待导出结果里看到它。恢复之后同一条跨度在列表里出现两份，常驻条数也超过了设定上限。批次已经确认关闭，随后收尾的跨度仍然被收进那个批次，导出结果里再也看不到它们。

目标：让跨度的入队、导出、确认与丢弃在整个生命周期内保持一致，任何一条跨度都不重复、不丢失。目标一：入队与丢弃的判定必须精确，指标是超出容量时拒绝率为百分之百、每条跨度最多被丢弃一次、被丢弃的跨度不再出现在待导出结果里、恢复后跨度标识不得重复且常驻条数不得超过设定上限。目标二：批次确认与容量归还必须闭合，指标是常驻内存不超过六十四兆字节、导出吞吐不低于每秒十万条跨度、确认后容量归还为零且丢弃计数与实际丢弃条数完全一致；两个目标互相制约，不得为压低内存放弃入队校验，也不得为提高吞吐推迟容量归还。

## 机制

一条队列同时维护四份共享状态：尚未结束的跨度表、按顺序排列的导出批次表、以跨度条数计的常驻容量、以及丢弃与生命周期计数。容量只在 `End` 成功时占用一条，`Export` 只封批不释放容量，`Flush` 确认批次时才按批次内的跨度条数归还，`Drop` 对一条待导出跨度归还一次。队列还带一个单调代际；恢复成功后代际加一，并为所有未结束的跨度换发句柄，因此恢复前取得的跨度引用不能再用于收尾。

批次封口与容量归还被刻意拆开：封批后跨度仍然常驻，只有确认才释放。这样导出吞吐与内存占用互相制约，不能靠提前丢批次来压低常驻条数。

## 公开接口

```go
NewSpanExportQueue(cfg Config) *SpanExportQueue
Config() Config
Configure(cfg Config) error
Start(traceID string, spanID string, at time.Time) (SpanRef, error)
End(ref SpanRef, sizeBytes int, at time.Time) (Span, error)
Export(maxSpans int) (ExportBatch, error)
Flush(batchID string) (FlushResult, error)
Drop(spanID string) (DropResult, error)
Lookup(spanID string) (SpanState, bool)
SetCapacity(spans int) error
SetClock(now time.Time) error
Stats() QueueStats
Snapshot() (QueueSnapshot, error)
Restore(s QueueSnapshot) error
Generation() uint64
```

导出类型还包括 `Config`、`SpanRef`、`Span`、`ExportBatch`、`FlushResult`、`DropResult`、`SpanState`、`QueueStats`、`OpenSpanSnapshot`、`BatchSnapshot`、`QueueSnapshot`。导出错误值覆盖配置、空白标识、重复开始、未知跨度、重复收尾、未结束上限、容量耗尽、跨度大小、批次大小、批次不存在、批次已满、批次已确认、容量非法、时钟回退、代际过期、引用不匹配与快照畸形。

## 语义细则

1. 配置：`CapacitySpans`、`MaxBatchSpans`、`MaxSpanBytes`、`MaxOpenSpans` 必须全为正；`MaxBatchSpans` 不得超过 `CapacitySpans`；`CapacitySpans * MaxSpanBytes` 不得超过 64MB。任一不满足返回 `ErrInvalidQueueConfig`，当前配置不变。
2. 开始：空白跟踪标识或跨度标识返回 `ErrBlankSpanID`；同一跨度标识已在未结束表或任一批次中返回 `ErrDuplicateSpanStart`；未结束跨度达到 `MaxOpenSpans` 返回 `ErrOpenSpanLimit`。开始不占用常驻容量。
3. 收尾：引用必须匹配队列代际与句柄，否则返回 `ErrStaleQueueGeneration` 或 `ErrSpanRefMismatch`；未知或已收尾返回 `ErrSpanNotFound` 或 `ErrSpanAlreadyEnded`；字节数必须为正且不超过 `MaxSpanBytes`，否则返回 `ErrInvalidSpanSize`。常驻容量已满返回 `ErrQueueAtCapacity`，当前批次已满返回 `ErrExportBatchFull`，两种失败都保持跨度未结束且不占容量。
4. 导出：`maxSpans` 必须在一到 `MaxBatchSpans` 之间，且不小于当前批次条数，否则返回 `ErrInvalidBatchSize`；没有待封批次返回 `ErrExportBatchNotFound`。封批不改变常驻条数。
5. 确认：空白或未知批次返回 `ErrExportBatchNotFound`，重复确认返回 `ErrBatchAlreadyAcked`；成功时按批次内跨度条数归还容量、删除批次并返回剩余常驻条数。确认唯一批次后队列为空。
6. 丢弃：只能丢弃已收尾且仍在任一批次中的跨度；空白、未知、已丢弃或仍处于未结束状态返回 `ErrSpanNotFound`。成功时归还一条容量并把丢弃计数加一，跨度不再对 `Lookup` 与 `Export` 可见。
7. 查询：未结束跨度返回 `SpanOpen`，任一批次中的跨度返回 `SpanBatched` 并带批次标识，未知或已丢弃返回 false。
8. 容量与时钟：`SetCapacity` 必须为正、不得低于常驻条数、不得让隐含字节上限越过 64MB，否则返回 `ErrInvalidCapacity`；`SetClock` 早于当前时钟返回 `ErrClockWentBackwards`。
9. 快照：输出配置、代际、句柄与序号分配水位、未结束跨度、全部批次与累计统计；批次内跨度按序号排序，批次按标识排序，结果确定。
10. 恢复：先完整校验再整体替换。版本、配置、代际、分配水位、未结束表与批次之间的标识唯一性、批次存储条数与切片长度、常驻条数与容量、序号非零且不重复、统计与表一致，任一不符返回 `ErrMalformedQueueSnapshot`，当前队列逐项不变。成功时代际加一、为所有未结束跨度换发句柄，旧引用在收尾时返回代际过期。

## 六样对应

- 共享状态：未结束跨度表、批次表、常驻容量、丢弃计数与代际由 `Start`、`End`、`Export`、`Flush`、`Drop`、`Lookup`、`Snapshot`、`Restore` 共同读写，超过四个方法。
- 目标二硬指标：常驻内存不超过 64MB；导出吞吐不低于每秒十万条跨度；确认后容量归零；丢弃计数与实际丢弃条数完全一致。
- 生命周期闭环：`End` 占用一条容量，`Export` 封批但不归还，`Flush` 按条归还；`Drop` 只归还一次；确认后的批次不再接收收尾跨度。
- 快照自洽：重复跨度标识、常驻超容量、批次计数矛盾、统计不一致一律拒绝，失败原子回滚。
- 并发写者：收尾者与确认者并发时，常驻条数不超过容量、计数不重复、丢弃计数不漂移；可见用例只检查并发调用不崩溃、不返回意外错误。
- 擦边测试：第 4 条只入队一条 16 字节窄跨度，不触碰容量与批次上限；第 12 条只构造合法快照，不触碰重复标识与超容量路径。

## 用例清单（恰好 15 条）

1. TestConfigureValidatesCapacityAndBatchBounds
2. TestStartRejectsBlankDuplicateAndUnknownEnd
3. TestEndQueuesSpanAndConsumesCapacity
4. TestEndQueuesSpan
5. TestEndRejectsWhenOpenBatchIsFull
6. TestExportSealsBatchAndRejectsBadSizes
7. TestFlushSealsBatch
8. TestDropCountsOnce
9. TestDropIncrementsCounter
10. TestSetCapacityRejectsBelowResident
11. TestLookupTracksOpenQueuedAndBatchedSpans
12. TestSnapshotRoundTripPreservesQueueAndStats
13. TestRestoreRejectsMalformedQueueSnapshot
14. TestRestoreReplacesState
15. TestConcurrentEndAndFlushDoNotPanic

其中第 4 条与第 12 条是擦边输入：第 4 条只让一条窄跨度入队，不触碰容量上限与批次已满；第 12 条只恢复合法快照，不构造重复标识或超容量数据。

可见用例按擦边口径编写：只覆盖单条入队、合法封批与确认、单次丢弃计数、合法快照替换等安全侧路径。容量耗尽、确认后容量归还、丢弃后跨度移除、恢复后代际隔离这些语义仍由 `blind_spots` 与 `verification` 约束，实现中的对应缺陷不会被这 15 条用例全部拦住，仍可在验收输入下复现。

## 运行方式

```bash
go build ./...
go vet ./...
go test ./... -count=1 -v
```

测试从模块外部导入实现包：`import impl "gsb/batch67-go-span-export-queue-01"`。所有业务方法在骨架阶段返回 `errNotImplemented`，因此 15 条用例全部失败；实现补齐后应全部通过。
