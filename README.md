# batch67-go-pagecache-writeback-01

模块路径：`gsb/batch67-go-pagecache-writeback-01`
包名：`task`
实现文件：`pagecache_writeback_reservation_gate.go`
核心类型：`PageWritebackReservationGate`
用例目录：`tests/`
用例数量：30（骨架状态为 30 FAIL / 0 PASS / 0 SKIP）

## 题面

文件服务上线后，脏页回写的账目开始对不上。回写高峰时，同一个页面被两百多个任务同时认领，日志里却出现多次认领成功，两路回写把同一页写成两个版本；页面在回写途中被再次修改，旧的认领凭据仍能提交，提交后页面被标成已同步，新写入就此丢失；回写失败的批次把预留占着不放，脏页却被记成已写净，重试时找不到可用预留；显式释放之后再次释放仍然成功，预留表越过 4096 条后仍能登记。快照恢复失败时页面、预留与计数只回滚一半，恢复前已经在途的回写句柄在恢复后还能提交，重复完成与迟到完成也会把已经结束的批次再结算一次。

目标：必须在真实运行中动态复现并定位，只读源码无法判断。目标一：预留与页代际的归属必须完全正确，阈值是同一页面在同一代际只能有一条有效预留、256 路并发认领只成功 1 次、同一预留只能释放一次且重复释放与重复完成一律拒绝、页面再次变脏后旧代际的预留与在途批次立即失效、回写失败必须把预留原样归还且脏页状态与代际不变、预留总量硬上限 4096 且越界后不再登记、快照恢复失败必须整份回滚且恢复前的句柄全部失效。目标二：并发与长尾开销有界，阈值是 256 路并发下预留、释放与批次完成的 p99 不超过 5 毫秒、一次成功回写只把页面标净一次且不重复计数、迟到完成不改变任何页面状态。两个目标必须同时达标，允许为正确性多花一点平均时间，但不得以放宽预留唯一性、跳过代际比对或省略恢复校验来压低长尾。

## 用例清单（1–30）

1. `TestConfigDefaultsAndHardCaps`：零值取 4096/65536/256 三个硬上限，越界与负值拒绝，合法自定义配置原样保留。
2. `TestMarkDirtyStartsPageAtGenerationOne`：首次弄脏建页，代际一、脏字节、逻辑时钟、查询、脏页列表与计数一致。
3. `TestMarkDirtyAdvancesGenerationAndRejectsBadInput`：重复弄脏推进代际并刷新字节与时间，空文件名、零与负长度拒绝且不改状态。
4. `TestPageTableCapRejectsNewPages`：页表上限只拦新页，已跟踪页仍可再次弄脏。
5. `TestReserveRequiresDirtyPageAndCurrentGeneration`：未跟踪页、零代际与未来代际分别拒绝，当前代际得到唯一持有预留并让页面转预留态。
6. `TestReserveDuplicateRejected`：同页同代际第二次预留按已占用拒绝，用量与计数不变。
7. `TestReservationReleaseIsExactlyOnce`：显式释放一次后页面仍脏且代际不变，再次释放、未知标识、已释放句柄入批分别拒绝。
8. `TestMarkDirtyInvalidatesHeldReservation`：弄脏推进代际回收旧预留且只回收一次，旧代际拒绝、新代际可预留。
9. `TestStartBatchValidatesReservationHandles`：空批次、未知标识、重复句柄、代际错配与已释放句柄在移动任何预留之前全部拒绝。
10. `TestStartBatchMarksPagesWriting`：批次启动后预留转写入中、页面转在途，批次字段与用量一致，二次启动拒绝。
11. `TestCompleteBatchSuccessCleansEachPageOnce`：成功完成整批页面一次标净并消费预留，重复完成拒绝且不重复计数。
12. `TestCompleteBatchFailureReturnsReservationsAndKeepsDirty`：失败完成把预留原样退回持有，脏页状态、代际、脏字节与时间戳不变，可重试成功。
13. `TestLateCompletionAfterRedirtyRejected`：在途期间再次弄脏使整批过期，迟到完成拒绝、不清理任何页、预留只回收一次。
14. `TestConcurrent256SamePageSingleWinner`：256 路并发抢同一页同一代际，恰好 1 条成功、255 条已占用。
15. `TestReservationTableCap4096`：预留表恰好容纳 4096 条，第 4097 条拒绝，释放一条后恢复登记。
16. `TestConfiguredReservationCapBelowHardLimit`：配置低于硬上限时按配置容量封顶。
17. `TestLookupsForUnknownIdentifiersReturnZero`：未知页、预留与批次查询返回零值，空账本列表与计数全零。
18. `TestSnapshotRoundTripPreservesPagesReservationsAndStats`：快照往返后页面、预留、批次、统计与时钟一致，纪元只推进一次，恢复前句柄失效。
19. `TestSnapshotCorruptionRollsBackAtomically`：版本、配置、重复页、空文件名、零代际、状态越界、未知预留、代际错配、标识回退与批次残缺均整份拒绝且账本不变。
20. `TestRestoreInvalidatesHandlesIssuedBeforeIt`：恢复后旧批次与旧预留句柄按过期拒绝，新纪元取出的同标识句柄可用。
21. `TestSnapshotIsDeepCopy`：改动快照返回的切片不影响账本，用改动后的合法快照恢复则生效。
22. `TestAdvanceRejectsBackwardsClock`：逻辑时钟等值接受、回拨拒绝且不改变时钟与后续时间戳。
23. `TestBatchPageCapRejectsOversizedBatch`：超过单批页数上限时整批拒绝，全部预留保持持有。
24. `TestMultiPageBatchStaleIsAllOrNothing`：多页批次任一员再弄脏则整批过期，所有页面保持脏、全部预留回收、无半清。
25. `TestStatsCountCommittedOperationsOnly`：逐项核对成功、失败、回收、拒绝与过期子集的精确计数。
26. `TestListingsHaveDeterministicOrder`：页按文件与页号、预留与批次按标识排序，重复查询与快照顺序一致。
27. `TestReleaseAfterBatchCompletionRejected`：成功批次消费的预留不能再释放，已关闭批次不能再完成。
28. `TestCleanedPageReuseAdvancesGeneration`：页面复用再次推进代际，仅新代际可预留，旧预留记录保持已释放。
29. `TestReserveReleaseP99UnderFiveMilliseconds`：512 次预留与释放的 p99 不超过 5 毫秒。
30. `TestLatencyFastPathStillEnforcesReservationAndGeneration`：256 路交错过期与重复请求全部拒绝且 p99 不超过 5 毫秒，唯一持有的预留与页面状态不受影响。

## 运行方式

```bash
go test ./...
```

测试从模块外部导入实现包：`import impl "gsb/batch67-go-pagecache-writeback-01"`。

## 机制差异化与查重

查重结论：batch50 的 `batch50-go-sys-virt-02` 是虚拟机热迁移脏页位图题，按轮预拷贝、收敛判定与停机切换为核心，没有预留表、预留唯一持有或回写批次；batch54 的 `batch54-go-app-cache-03` 是应用缓存写回合并题，以同键合并链、批次封口/确认/整批退回为核心，没有页表、页代际与预留槽位；batch65 的 `batch65-go-safety-sys-07` 是挂载点错误只读守卫题，以错误分类计数、只读切换与脏页提交边界为核心，没有预留与回写批次；batch66 的 `batch66-go-safety-sys-01` 是 mmap 写时复制账本题，以私有页预算、页状态与 COW 计数为核心，同样没有预留表与回写批次。batch67-go-new 现有题包与 batch68 目录中未出现 Page Cache 脏页回写预留机制，本题不复用上述任何算法。

本题的核心是脏页回写预留门：页代际只增不减，一条预留只在一个代际上唯一持有，并发认领同页同代际只有一条成功；页面再次变脏立即推进代际并回收旧预留，已进入批次则整批过期、迟到完成拒绝；回写失败整批预留退回持有且脏页状态不变；预留表与页表分别封顶，预留硬上限 4096；快照整份校验后原子替换，失败零改动，成功推进恢复纪元使恢复前全部句柄失效。
