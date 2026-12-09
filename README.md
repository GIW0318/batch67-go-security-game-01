# batch67-go-artifact-lease-mirror-01

- 模块路径：`gsb/batch67-go-artifact-lease-mirror-01`
- 包名：`task`
- 实现文件：`artifact_lease_mirror.go`
- 核心类型：`ArtifactLeaseMirror`
- 用例目录：`tests/`

## 题目

镜像仓库的构建产物租约账本。每个租约绑定仓库、持有者、预留字节数、句柄代际与到期时刻；每个仓库有独立的字节配额。释放、提交、到期回收都必须把预留字节恰好归还一次，归还后的额度必须能被新租约立即复用；释放、提交或到期之后的旧句柄不得再续期或提交。

题面第一段只描述可观测异常：租约释放后额度不回来；批量过期清理后新租约仍报额度满；恢复后额度与租约数量对不上；旧凭据还能续期；并发回收时同一份额度被归还两次或永久消失。

第二段给出两个目标：

- 目标一：租约生命周期与额度账目的正确性，含释放/提交/到期各归还一次、旧句柄失效、恢复按租约重算额度、五类不自洽快照整次拒绝。
- 目标二：内存与吞吐硬指标，镜像常驻内存不超过一百二十八兆字节，租约操作吞吐不低于每秒五千次，并发下无额度泄漏或双扣。

## 共享状态

1. `leases`：租约表，键是租约编号，值是带 `Generation` 与 `Expires` 的句柄快照。
2. `limits` / `used`：每仓库字节配额与已用字节。
3. `generation`：句柄代际，恢复后严格前进，旧代际句柄一律失效。
4. `stats`：获取、续期、释放、提交、过期、拒绝计数，以及按当前租约表计算的活跃数与持有字节。
5. `now`：由 `SetClock` 注入的时钟，所有到期判断只读这个时钟。

## 导出方法

```go
NewArtifactLeaseMirror(cfg LeaseConfig) *ArtifactLeaseMirror
Config() LeaseConfig
Configure(cfg LeaseConfig) error
SetQuota(repo string, limit int64) error
SetClock(now time.Time) error
Now() time.Time
Acquire(req LeaseRequest) (Lease, error)
Renew(handle Lease, extend time.Duration) (Lease, error)
Release(handle Lease) error
Commit(handle Lease) error
Expire() (int, error)
Quota(repo string) QuotaInfo
Lookup(id string) (Lease, bool)
Stats() LeaseStats
Generation() uint64
Snapshot() ([]byte, error)
Restore(data []byte) error
```

`Configure`、`SetQuota`、`SetClock`、`Acquire`、`Renew`、`Release`、`Commit`、`Expire`、`Snapshot`、`Restore` 在桩状态下全部返回 `errNotImplemented`；构造函数与纯读取方法返回可用对象或当前字段。

## 行为要求

1. `Acquire` 校验编号、仓库、持有者非空，字节数为正；`TTL` 为零时取 `DefaultTTL`，超过 `MaxTTL` 拒绝。活跃租约编号重复返回 `ErrMirrorLeaseActive`；租约表达到 `MaxLeases` 返回 `ErrMirrorLeaseTableFull`；仓库已用加本次字节超过该仓库配额返回 `ErrRepoQuotaFull`。恰好等于配额允许。
2. 仓库配额优先取 `SetQuota` 设置的值，否则取 `DefaultRepoQuota`。`Quota` 必须同时报告上限、已用、可用与活跃租约数，未出现的仓库报告默认上限、零已用。
3. `Renew` 要求句柄编号存在、代际等于账本代际、延长量为正；新到期时刻为原到期时刻加延长量，且距当前时钟不得超过 `MaxTTL`。代际不符返回 `ErrMirrorHandleStale`，未知编号返回 `ErrMirrorLeaseAbsent`，已到期返回 `ErrMirrorLeaseDue`。
4. `Release` 与 `Commit` 成功后删除租约并把字节归还仓库，二者对同一租约只允许成功一次；重复释放或重复提交返回 `ErrMirrorLeaseAbsent`，代际不符返回 `ErrMirrorHandleStale`，已到期返回 `ErrMirrorLeaseDue`。
5. `Expire` 按当前时钟扫掉所有到期租约，每条租约恰好归还一次，返回本次回收条数；未到期的租约不受影响；重复调用返回零。
6. `Snapshot` 先按当前时钟清理到期租约，再序列化 `MirrorSnapshot`：版本、代际、快照时钟、每仓库上限与已用、活跃租约列表、计数。快照必须自洽：已用等于该仓库活跃租约字节之和。
7. `Restore` 先整体校验再原子替换全部状态。版本必须为 1；重复租约编号、已用超过上限、已用与租约字节之和不一致、过期租约仍标记为活跃、租约代际大于快照代际、租约仓库没有配额记录，全部返回 `ErrBadSnapshot`，且失败时租约表、配额、代际、计数逐项不变。
8. `Restore` 成功后把快照时钟、配额、租约与计数整体装回，代际取当前代际与快照代际较大者加一，并把所有恢复出的租约重新盖成新代际；恢复前发出的任何句柄续期、释放、提交均返回 `ErrMirrorHandleStale`，只有 `Lookup` 重新取到的新句柄可用。
9. 所有业务方法在桩实现中返回 `errNotImplemented`；`Config`、`Now`、`Quota`、`Lookup`、`Stats`、`Generation` 只读取当前字段，桩状态不泄露任何部分结果。

## 15 条用例

1. `TestAcquireBindsLeaseFields`：租约身份、代际、默认到期、配额视图与精确查找一致。
2. `TestAcquireRejectsInvalidRequest`：空编号、空仓库、空持有者、零字节与负字节全部拒绝，账本无变化。
3. `TestAcquireRejectsDuplicateAndLimit`：活跃编号重复是重复错误，达到租约表上限是上限错误，已用不受影响。
4. `TestAcquireEnforcesRepoQuota`：恰好占满配额允许，超出返回配额错误，其他仓库独立计费。
5. `TestReleaseRemovesLease`：释放后租约消失，重复释放报不存在，释放计数为 1。
6. `TestRenewExtendsDeadline`：续期从原到期时刻延长，代际与持有者不变，只增加续期计数。
7. `TestRenewRejectsBadExtend`：零延长与负延长被拒绝，租约到期时刻保持不变。
8. `TestExpireRemovesDueLeases`：只回收到期租约，到期租约消失、未到期租约保留，再次回收为零。
9. `TestExpireSkipsLeasesBeforeDeadline`：到期前一秒不回收；到期时刻续期、提交、释放均报已过期；随后回收恰好一次。
10. `TestCommitRemovesLease`：提交后租约移除、提交计数为 1，重复提交或再释放报不存在。
11. `TestQuotaReportsPerRepoUsage`：多仓库上限、已用、可用、活跃数互不串扰，释放只影响本仓库。
12. `TestConcurrentReleaseAndExpireDoNotPanic`：八条租约一半并发释放、一半并发过期，无错误且计数精确。
13. `TestMirrorSnapshotRestoreRebindsHandles`：快照恢复配额、租约、时钟与计数，代际前进，旧句柄失效，新句柄可续期。
14. `TestMirrorRestoreRejectsUnreadableSnapshot`：空、乱码、空对象、错误版本全部拒绝，现有租约与配额不变。
15. `TestRestoreRejectsTruncatedSnapshot`：半截快照、缺少最后一个字节、未闭合的 JSON 全部拒绝。

## 运行

```bash
cd "/mnt/d/CC-领域专项/工作区/batch67-go-new/batch67-go-artifact-lease-mirror-01"
export GOCACHE=/home/admin/.cache/go-build-2p
gofmt -w .
go build ./...
go vet ./...
go test ./... -count=1 -v
```

桩状态下 15 条用例全部失败（15 FAIL / 0 PASS / 0 SKIP），实现完成后应全部通过。
