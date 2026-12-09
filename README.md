# batch67-go-safety-net-21

- 模块路径：`gsb/batch67-go-safety-net-21`
- 包名：`task`
- 实现文件：`dhcpv6_pd_lease_gate.go`
- 核心类型：`Dhcpv6PdLeaseGate`
- 用例目录：`tests/`
- 用例数量：30（相互独立，桩实现下 30 FAIL / 0 PASS / 0 SKIP）

## 题面

前缀委派服务近期故障频发：同一请求方标识经不同中继链路接入时，两处租约拿到同一段前缀，链路漂移后旧链路仍能续租；中继信息缺失、字段残缺，或把甲链路的消息原样搬到乙链路时，服务端照单全收；零星冲突过后，池内空闲前缀被切成碎片，携带连续前缀提示的请求要么被悄悄换成别处的前缀，要么把整块拆开下发。两百多条请求同时用同一标识、同一前缀提示涌入时，成功条数偶尔超过一条，租约总数越过四千仍继续签发，重复释放还会把已经回收的前缀再次改回占用。续租与重绑在 T2 两侧的判定偶有颠倒，时钟回拨后旧租约被延长，过期瞬间仍能释放；快照恢复失败后，请求方标识、链路、前缀、定时器与代际出现部分改写。

目标：必须在真实运行中动态复现并定位，只读源码无法判断。目标一：前缀唯一性、请求方与链路绑定必须完全正确，验收阈值是同一标识经不同中继链路的租约互不串用、中继缺失、伪造与跨链路重放拒绝率 100%、4096 段池上 256 路并发同一提示只成功 1 条、同一前缀被两方同时持有的记录数为 0；目标二：碎片回收、定时器与快照的时序必须严格，验收阈值是交错释放与续租后最大连续块仍可整块分配、碎片无法满足提示时全部明确拒绝且不改发、T2 边界续租被拒而重绑可用、时钟回拨与重复释放不改变既有状态、快照失败原子回滚且恢复后标识、链路、前缀、定时器与代际逐项一致，单次操作 p99 不超过 5 毫秒。两个目标必须同时达标，不得以放宽前缀唯一性或链路校验换取更低时延。

## 新增难点

- Relay Agent 多链路：同一 DUID 经不同中继链路请求时按链路分别建租，前缀全局唯一且互不串用；中继信息缺失、链路不符、字段残缺、跳数异常、未知链路与信封跨链路重放全部拒绝，成功变更才消耗信封。
- 前缀池碎片与回收：支持 2 的幂次连续前缀块整块授予，块内每个子前缀都归同一租约；交错释放与续租后仍能定位并授予最大连续块；碎片无法拼出请求块时明确拒绝，绝不拆分或改发别处前缀。
- 并发与预算：256 路同一 DUID、同一绑定、同一提示只成功 1 次；128 个不同 DUID 抢同一提示只成功 1 次；租约表硬上限 4096，池再大也不能越过，释放一条才允许补签一条。
- 时序与状态机：T1 边界续租成功、T2 边界续租被拒而重绑可用、到期前一刻仍可续租、到期瞬间续租/重绑/释放/声明全部拒绝；时钟回拨拒绝，重复释放与旧报文回放不得影响复用后的新租约；代际严格递增，状态不回退到新授予。
- 快照原子性：快照逐条校验版本、池、定时器推导、块范围与对齐、客户端唯一键、隔离窗口、统计与序列；任一校验失败整体回滚，活动租约、隔离队列、计数与序列完全不变；恢复后 DUID、IAID、链路、前缀、块大小、T1/T2、到期时刻与代际逐项一致，后续操作从快照代际继续递增。

## 用例清单（1–30）

1. `TestAllocateWithHintBindsDUIDAndLink`
2. `TestAllocateWithoutHintUsesLowestFreePrefix`
3. `TestAllocateDuplicateClientAndSamePrefixRejected`
4. `TestPrefixHintStrictAdmissionRejected`
5. `TestBadIdentityAndLifetimeRejected`
6. `TestConfigValidationBounds`
7. `TestLeaseTimersAndGenerationAdvance`
8. `TestPoolExhaustionAt4096Budget`
9. `TestReleaseAndDuplicateReleaseIdentity`
10. `TestDeclineQuarantineLifecycle`
11. `TestReclaimExpiryBoundaryAndClockRollback`
12. `TestRenewT1T2BoundaryAndStateMachine`
13. `TestRenewWrongIdentityAndExpiryInstant`
14. `TestRebindMovesLinkAndKeepsPrefix`
15. `TestRelayRequiredAndForgedRejected`
16. `TestRelayMultiLinkIsolation`
17. `TestRelayCrossLinkReplayRejected`
18. `TestFragmentationLargestContiguousBlock`
19. `TestFragmentedHintRejectedWithoutFallback`
20. `TestConcurrent128SameHintOnlyOneWinner`
21. `TestConcurrent256SameClientOnlyOneWinner`
22. `TestConcurrentMixedWorkloadInvariants`
23. `TestDualObjectiveLatencyVersusStrictValidation`
24. `TestSnapshotRestoreItemWiseConsistency`
25. `TestSnapshotFailureAtomicRollback`
26. `TestSnapshotRejectsInconsistentLeaseGraph`
27. `TestSnapshotRestorePreservesGenerationAndTimers`
28. `TestAllocationP99UnderFiveMilliseconds`
29. `TestRelayRebindMigrationAndReplayRejected`
30. `TestStateMachineNeverRegressesAcrossReplay`

## 运行方式

```bash
go test ./...
```

桩实现下预期结果为 30 条全部失败、无跳过；gofmt、build 与 vet 必须通过。

## 机制差异化

现有 batch63 的 DHCPv6 前缀题侧重按登记顺序取空闲前缀与到期冷却，现有 batch65 的 PD 仲裁题侧重池前缀对半切分、代际与退役队列。本题不复用切分算法，核心是 IA_PD 租约门：中继信封与链路绑定共同裁决前缀归属，前缀全局唯一；提示只做严格准入而不改发替代前缀；连续前缀块整块授予、整块续租与整块回收；T1/T2 各自只放行对应窗口，重绑保留同一前缀并迁移链路；冲突整块隔离；快照全量校验后原子替换，并精确保留定时器与代际。
