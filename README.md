# batch67-go-lsm-compaction-lease-01

- 模块路径：`gsb/batch67-go-lsm-compaction-lease-01`
- 包名：`task`
- 实现文件：`lsm_compaction_lease_gate.go`
- 核心类型：`CompactionLeaseGate`
- 用例目录：`tests/`

## 题面

一次夜间合并后，同一段键范围被两个后台任务同时改写，清单里冒出重复输出，旧输入文件在读取任务仍引用时被删掉；落盘与合并交错时，刚写入的数据在合并结果里整段消失，重启后又换了一份清单。把输入文件的版本换掉后，先前拿到的合并凭据仍能继续提交，范围有重叠的第二个任务也被放行；并发升到二百五十六路时，同一范围的合并竟然同时开工，租约表接近四千条时开始超发或长时间卡住。快照恢复失败后，文件表、租约和计数只回退了一半；恢复成功后，恢复前发出的合并凭据还能读写新的文件表。

目标：必须在真实运行中动态复现并定位，只读源码无法判断。目标一：租约与代际的正确性，阈值是同一键范围同时最多一个有效合并租约、二百五十六路同范围请求恰好一个成功、输入文件代际变化或删除后旧凭据立即失效、部分重叠与完全同范围一律拒绝、恢复失败时文件表与租约逐项不变、恢复后旧凭据全部失效；目标二：容量、时序与长尾的硬指标，阈值是租约表硬上限四千零九十六且不超发、落盘与合并交错时重叠落盘必须让位且租约释放后可继续、单次申请的长尾不超过五毫秒、并发下无崩溃、死锁与泄漏。两者相互制约，允许用租约索引与范围比较换取吞吐，但不得为降低长尾或提高吞吐放宽租约独占、代际匹配与重叠范围校验，也不得为通过并发检查牺牲快照原子性；两个阈值必须同时达标，空值、重复、越界、删除后重注册与恢复时点交错等边界不得退化。

## 关键方法

```go
NewCompactionLeaseGate(cfg GateConfig) (*CompactionLeaseGate, error)
Config() GateConfig
RegisterSSTable(table SSTable) error
RemoveSSTable(id string) error
SSTable(id string) (SSTable, bool)
SSTables() []SSTable
AcquireCompaction(req CompactionRequest) (CompactionLease, error)
ValidateLease(lease CompactionLease) error
ReleaseLease(leaseID uint64) error
Lease(leaseID uint64) (CompactionLease, bool)
Leases() []CompactionLease
LeaseCount() int
CompleteCompaction(lease CompactionLease, outputs []SSTable) error
Flush(table SSTable) (uint64, error)
FlushSequence() uint64
Snapshot() ([]byte, error)
Restore(data []byte) error
Epoch() uint64
Stats() LeaseStats
RangeOverlap(a, b KeyRange) bool
```

## 行为要求

1. `GateConfig` 的两个字段为零时分别取 `DefaultMaxLeases` 与 `DefaultMaxInputsPerCompaction`；负值、零以外的非法小值或超过硬上限的值返回 `ErrInvalidConfig`，不做截断。
2. `SSTable` 的标识必须非空、代际从 1 开始、层级落在 `[0, MaxLevel]`、`[Smallest, Largest)` 为非空区间；任一不满足返回 `ErrInvalidSSTable`。
3. 同一标识同代际重复登记返回 `ErrDuplicateSSTable`，低代际返回 `ErrStaleGeneration`，高代际替换描述并撤销所有引用旧代际的活动租约；删除未知标识返回 `ErrUnknownSSTable`，删除成功同样撤销引用该标识的租约。
4. 键范围一律为半开区间 `[Start, End)`；端点为空或 `Start >= End` 返回 `ErrInvalidRange`。`RangeOverlap` 只在两个合法区间真正相交时返回真，共享一个端点的相邻区间不重叠。
5. 申请租约按固定顺序校验：范围、输入数量、输出层级、逐项输入引用、输出层级与输入层级的关系、范围独占、租约表容量。输入数量必须在 `[1, MaxInputsPerCompaction]`；输出层级必须在 `[1, MaxLevel]`；输入必须同层且输出层级恰好高一层。
6. 每个输入引用携带调用方观察到的代际。标识为空或代际为零返回 `ErrInvalidInput`，重复标识返回 `ErrDuplicateInput`，未知标识返回 `ErrUnknownSSTable`，代际不符返回 `ErrInputGeneration`，输入层级不一致或输出层级不匹配返回 `ErrLevelMismatch`，输入未完整落在申请范围内返回 `ErrInputNotContained`。
7. 活动租约按范围互斥：部分重叠与完全同范围都返回 `ErrLeaseConflict`；租约表达到配置上限（最大 4096）后，即使请求范围空闲也返回 `ErrLeaseLimit`，不得覆盖或超发。
8. 成功租约按标识升序保存输入引用，深拷贝范围与引用，记录申请时的注册表纪元与 flush 水位。调用方修改请求或返回句柄不得影响账面租约；`Lease`、`Leases`、`SSTable`、`SSTables` 都返回副本。
9. `ValidateLease` 先比较零标识与纪元：零标识返回 `ErrLeaseUnknown`，纪元不符返回 `ErrLeaseStale`。句柄不在活动表时，输入缺失返回 `ErrInputMissing`、代际变化返回 `ErrInputChanged`，否则返回 `ErrLeaseStale`；句柄在活动表时以账面引用复核代际。
10. `ReleaseLease` 只接受活动租约号，零或未知编号返回 `ErrLeaseUnknown`；成功释放后范围与容量立即可复用，重复释放仍返回 `ErrLeaseUnknown`。
11. `CompleteCompaction` 先复核租约，再校验输出：输出数量必须在 `[1, MaxInputsPerCompaction]`，每个输出必须描述合法、层级等于租约输出层级、完整落在租约范围内、标识不与现有文件或同批输出冲突、同批输出两两不重叠；任一失败返回 `ErrInvalidOutput` 且不删除输入、不登记输出、不释放租约。成功后原子删除全部输入、登记输出并释放租约。
12. `Flush` 只接受合法的 L0 描述；层级非零返回 `ErrInvalidLevel`，标识已存在返回 `ErrDuplicateSSTable`，范围与任一活动租约重叠返回 `ErrFlushConflict`。成功时推进 flush 水位并返回新序列；被拒绝的 flush 不改变文件表与水位。非重叠 flush 可以继续，已有租约保存的水位快照不变。
13. `Snapshot` 在魔数、版本、载荷长度与 SHA-256 校验和之后序列化配置指纹、纪元、flush 水位、租约号水位、文件表、活动租约与计数，并增加保存计数。`Restore` 先整体校验，再原子替换全部状态并把纪元推进到严格大于恢复前与快照内纪元的值；恢复出的租约换发新纪元句柄，恢复前的所有句柄失效。损坏、长度不符、校验和不符返回 `ErrBadSnapshot` 或 `ErrSnapshotChecksum`，配置不符返回 `ErrSnapshotConfig`；失败只增加失败计数，其余状态逐项不变。
14. 所有导出的错误方法在桩实现中返回 `errNotImplemented`；纯 getter 返回零值。桩不发布任何部分状态。

## 30 条用例清单

每条用例都自行构造账本，不依赖其他用例的执行顺序或状态。

1. `TestConfigDefaultsAndLimits`：零配置取默认值，硬上限与最小配置可用。
2. `TestConfigRejectsInvalidBounds`：两个配置字段的负值与越界值都被拒绝。
3. `TestRegisterSSTableValidatesFields`：空标识、零代际、越界层级、空端点与空区间被拒绝。
4. `TestRegisterSSTableGenerationRules`：同代际重复、低代际回退、高代际替换。
5. `TestRemoveSSTableUnknownAndDelete`：未知删除、成功删除、删除后重注册。
6. `TestAcquireRejectsInvalidRange`：空端点、倒置与零宽范围被拒绝。
7. `TestAcquireRejectsUnknownAndDuplicateInputs`：空输入表、未知标识、重复标识、空标识、零代际。
8. `TestAcquireRejectsStaleInputGeneration`：请求中的旧代际被拒绝，新代际可申请。
9. `TestAcquireRejectsInputOutsideLeaseRange`：输入起点低于或终点高于租约范围都被拒绝，恰好贴合可通过。
10. `TestAcquireRejectsLevelMismatch`：输入跨层、输出跳层、输出层级越界。
11. `TestAcquireReturnsSortedRefsAndCopies`：输入按标识排序，请求与返回句柄都不与账面别名。
12. `TestAcquireRejectsOverlappingRange`：部分重叠被拒绝，区间谓词判定正确。
13. `TestAcquireAllowsAdjacentRanges`：共享端点的三个相邻半开区间可同时持有。
14. `TestAcquireRejectsSameRangeConflict`：不同输入但完全同范围仍冲突。
15. `TestConcurrent256SameRangeAcquiresExactlyOneLease`：256 路同范围申请恰好 1 成功、255 冲突。
16. `TestLeaseTableCap4096`：4096 条不重叠租约可占满，第 4097 条合法请求返回上限错误。
17. `TestReleasedLeaseFreesCapacityAndRange`：单条上限下释放后容量与范围可复用。
18. `TestValidateLeaseAndLookup`：句柄校验、精确查找、列表、未知编号与纪元失配。
19. `TestGenerationChangeInvalidatesOldLease`：输入代际替换使旧租约失效，旧句柄报变化，完成被拒，新代际可租。
20. `TestRemovedInputInvalidatesOldLease`：输入删除使旧租约失效，旧句柄报缺失，重注册后可租。
21. `TestReleaseLeaseUnknownAndDoubleRelease`：零编号、重复释放、释放后句柄失效、范围可复用。
22. `TestCompleteCompactionAppliesOutputsAtomically`：完成后输入消失、输出出现、租约消耗。
23. `TestCompleteCompactionRejectsStaleLeaseWithoutMutation`：代际变化后的旧句柄不能发布输出或删除输入。
24. `TestCompleteCompactionRejectsInvalidOutputsWithoutMutation`：空输出、层级错误、越界、非法描述、标识冲突、输出互重叠都原子拒绝，随后合法输出可通过。
25. `TestFlushValidationAndSequence`：L0 限制、重复标识、非法范围与水位递增。
26. `TestFlushOverlapGateAndReleaseOrdering`：重叠 flush 让位、相邻 flush 继续、释放后同范围 flush 提交、租约水位快照不变。
27. `TestSnapshotRoundTripRestoresRegistryLeaseAndFlush`：快照恢复文件表、活动租约、flush 水位与配置，快照后的变更消失。
28. `TestSnapshotRestoreFailureIsAtomic`：截断、损坏、校验和破坏与配置不符都整次回滚，随后合法快照仍可恢复。
29. `TestRestoreInvalidatesPriorLeaseHandles`：恢复推进纪元，旧句柄失效，新纪元句柄可完成 compaction。
30. `TestThroughputShortcutCannotRelaxLeaseOrGenerationValidation`：256 路重叠申请保持独占且 p99 不超预算，代际替换仍使旧句柄失效并拒绝旧代际请求。

## 运行

```bash
cd /mnt/d/CC-领域专项/工作区/batch67-go-new/batch67-go-lsm-compaction-lease-01
go test ./...
```

桩状态下 30 条用例全部失败，0 通过，0 跳过，0 panic；实现完成后 30 条用例应全部通过。
