# batch67-go-tenant-admission-lease-01

- 模块路径：`gsb/batch67-go-tenant-admission-lease-01`
- 包名：`task`
- 实现文件：`tenant_admission_lease_gate.go`
- 用例目录：`tests/`

## 题面

计费日切换后，平台侧的准入账目出现多组对不上的结果：同一租户在流量高峰同时拿到两张仍在有效期内的租约，两张租约各自放行在途预留，实际占用越过配额；租约已经过期，后续提交仍被接受，重复续期又把到期时间向后推了一整段；释放请求撞上尚未结束的预留时，租约状态与在途数量各说各话。配额表填满后新租户仍被写入，旧租约在恢复后继续提交也能成功；一次损坏的恢复载荷留下半套配额与租约，恢复过程中有的请求记在旧代际，有的记在新代际，前后账目无法闭合。

目标：必须在真实并发与恢复过程中动态复现并定位，只看代码无法判断。目标一：租户身份、租约代际与配额边界必须严格，指标是同一租户数百路并发申请只能有一张有效租约、在途预留绝不越过配额、配额表达到上限后不再接纳新租户、过期与旧代际句柄的续期、提交、释放一律拒绝。目标二：快照恢复与过期时序必须完整一致，指标是恢复失败时活动租约、在途预留、配额与计数逐项不变，恢复成功后旧句柄全部失效而租约与预留只落在单一新代际，恢复期间每个请求完整落在旧代际或新代际、重复续期与释放的先后结果确定、恢复前后的在途与已提交数量闭合。两个目标相互制约，不得为降低长尾耗时放宽配额与预留校验，也不得为提高并发吞吐放弃快照一致性，两个指标必须同时达标。

## 运行方式

```bash
go test ./...
```

## 用例清单（1–30）

1. TestRegisterTenantQuotaValidation
2. TestRegisterTenantQuotaUpdateKeepsUsage
3. TestQuotaTableCapacity4096
4. TestQuotaTableHardCapIgnoresLargerConfig
5. TestAcquireLeaseRequiresRegisteredTenant
6. TestAcquireLeaseIssuesGenerationAndExpiry
7. TestConcurrent256SameTenantSingleLease
8. TestAcquireAfterExpiryReclaimsOldLease
9. TestRenewLeaseExtendsExpiryAndRenewalCount
10. TestRenewAtExpiryBoundaryRejected
11. TestDuplicateRenewalAtSameInstantRejected
12. TestRenewWithOldGenerationHandleRejected
13. TestReleaseRejectsOpenReservations
14. TestReleaseThenDuplicateReleaseAndReacquire
15. TestReserveOverQuotaRejectedAtomically
16. TestReserveInvalidUnitsAndHandle
17. TestConcurrentReservationsNeverExceedQuota
18. TestReserveAfterLeaseExpiryRejected
19. TestReservationPerLeaseLimitEnforced
20. TestCommitReservationMovesInFlightToCommitted
21. TestCommitReservationTwiceRejected
22. TestAbortReservationFreesQuota
23. TestCommitAfterLeaseExpiryRejected
24. TestSweepExpiredAbortsOpenReservations
25. TestSnapshotRoundTripPreservesQuotaAndLeases
26. TestRestoreAdvancesGenerationAndRejectsOldHandle
27. TestRestoreFailureAtomicRollback
28. TestConcurrentRestoreOnlyWholeGenerations
29. TestQuotaLoweringDoesNotEvictInFlight
30. TestDualObjectiveNoQuotaRelaxationUnderLatencyPressure
