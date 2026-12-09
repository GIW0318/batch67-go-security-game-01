# batch67-go-cas-build-cache-01

- 模块路径：`gsb/batch67-go-cas-build-cache-01`
- 包名：`task`
- 实现文件：`cas_build_cache.go`
- 核心类型：`CASBuildCache`
- 用例目录：`tests/`

## 题目

内容寻址的构建产物缓存。每个产物按摘要存储，记录字节数、持有者租约与 pin 标记；整份缓存有字节预算与 blob 数量上限，另有一个回收代际。清理只能回收既没有持有者租约、也没有被 pin 的产物；解除引用必须按持有者逐个归还，重复解除不得把引用数减成负数；重复上传同一摘要只计一次字节；清理之后再次读取必须报告不存在。快照不得信任其中的字节总数与引用数，恢复时要按产物与租约逐项重算。

题面第一段只描述可观测异常：清理后仍在使用的产物取不到；缓存占用只增不减；重复上传同一产物后预算被吃满；引用数被减成负数；恢复后字节与引用数对不上；已清掉的产物还能取到。

第二段给出两个目标：

- 目标一：缓存引用与回收的正确性，含受保护产物回收数为零、引用数不为负、重复上传只计一次、清理后读取报不存在、恢复按产物重算、七类不自洽快照整次拒绝。
- 目标二：容量与时序硬指标，缓存常驻字节不超过二百五十六兆字节，单次清理长尾不超过五毫秒，并发下不删除受保护产物且不重复计费。

## 共享状态

1. `blobs`：blob 表，摘要映射到字节数、媒体类型与不可变描述。
2. `pins`：持有者租约表，摘要映射到持有者集合，引用数由集合大小派生。
3. `cfg.MaxBytes` / `cfg.MaxBlobs`：字节预算与 blob 表上限。
4. `generation`：回收代际，每次清理严格加一，恢复后严格前进。
5. `stats`：上传、读取、命中、未命中、pin、unpin、清理、淘汰、拒绝计数，以及按当前表派生的 blob 数、pin 数与已用字节。

## 导出方法

```go
NewCASBuildCache(cfg CacheConfig) *CASBuildCache
Config() CacheConfig
Configure(cfg CacheConfig) error
SetBudget(bytes int64) error
Put(blob Blob) (Blob, error)
Get(digest string) (Blob, error)
Pin(digest, holder string) (Blob, error)
Unpin(digest, holder string) (Blob, error)
GC() (GCResult, error)
Verify() (VerifyReport, error)
Lookup(digest string) (Blob, bool)
Stats() CacheStats
Generation() uint64
Snapshot() ([]byte, error)
Restore(data []byte) error
```

`Configure`、`SetBudget`、`Put`、`Get`、`Pin`、`Unpin`、`GC`、`Verify`、`Snapshot`、`Restore` 在桩状态下全部返回 `errNotImplemented`；构造函数与纯读取方法返回可用对象或当前字段。

## 行为要求

1. `Put` 校验摘要非空、字节数为正；同一摘要同字节数幂等返回已有记录且不重复计费，同摘要不同字节数返回 `ErrArtifactSizeConflict`；新 blob 超出 `MaxBytes` 返回 `ErrCacheByteCeiling`，超出 `MaxBlobs` 返回 `ErrArtifactSlotsFull`；入参中的引用数与 pin 标记被忽略。
2. `Get` 读取已存产物；不存在或已被清理返回 `ErrNotFound`；命中与未命中分别累计。读取不改变引用数。`Lookup` 只查表、不计数、不报错。
3. `Pin` 要求摘要存在、持有者非空；同一持有者重复 pin 返回 `ErrHolderAlreadyPinned`，未知摘要返回 `ErrNotFound`，空持有者返回 `ErrInvalidArgument`。pin 成功后引用数等于持有者集合大小，`Pinned` 为真。
4. `Unpin` 只移除指定持有者；未知摘要返回 `ErrNotFound`，持有者未 pin 返回 `ErrHolderNotPinned`；重复解除不得改变引用数，也不得减成负数；最后一个持有者移除后 `Pinned` 变为假。
5. `GC` 只回收引用数为零且未被 pin 的产物，删除时从已用字节中恰好扣一次，返回按摘要排序的淘汰列表、释放字节、代际与新表大小；每次调用代际严格加一；受保护产物淘汰数必须为零。清理后 `Get` 与 `Lookup` 都看不到已删产物。
6. `Verify` 按 blob 表与持有者租约重算：blob 数、pin 数、引用总数、已用字节、预算、代际与一致性标记。一致性要求已用字节等于各 blob 字节之和、每条引用的 blob 都存在、每个 blob 的引用数与持有者数一致。
7. `SetBudget` 拒绝零或负预算（`ErrInvalidArgument`）与低于当前已用字节的预算（`ErrBudgetUnderUsed`）；调高后新上传可按新预算使用。`Configure` 对非法上限返回 `ErrInvalidConfig`。
8. `Snapshot` 序列化 `CacheSnapshot`：版本、回收代际、预算、已用字节、blob 列表（摘要、媒体类型、字节、引用数、pin 标记）、持有者租约列表与计数；快照中的已用字节必须等于 blob 字节之和，每个 blob 的引用数必须等于对应的持有者租约数。
9. `Restore` 先整体校验再原子替换。版本必须为 1；重复摘要、字节总数与 blob 之和不一致、引用数为负、pin 指向不存在的摘要、引用数与租约数不一致、pin 标记与引用数矛盾、预算非正或已用超过预算，全部返回 `ErrBadSnapshot`，失败时表、预算、代际与计数逐项不变。
10. `Restore` 成功后代际取当前代际与快照代际较大者加一，按 blob 与租约重算引用数、pin 数和已用字节，并装回预算与计数。
11. 所有业务方法在桩实现中返回 `errNotImplemented`；`Config`、`Lookup`、`Stats`、`Generation` 只读取当前字段，桩状态不泄露任何部分结果。

## 15 条用例

1. `TestPutValidatesBlob`：空摘要、零字节、负字节、超出预算的上传分别报对应错误，缓存保持空。
2. `TestPutDedupesDigestAndBytes`：同摘要同字节幂等且只计一次，不同字节报冲突且账目不变，校验重算一致。
3. `TestPutCountsResidentBytes`：两次上传后已用字节按 60 加 40 累加为 100，blob 数为 2。
4. `TestSetBudgetStoresValue`：设置成功后配置与统计中的预算值同步为 200 与 512。
5. `TestGetReportsHitMissAndNotFound`：命中返回正确描述，未命中报不存在，命中与未命中计数精确。
6. `TestPinAddsHolderAndProtectsBlob`：两个持有者依次增加引用，重复 pin 报已 pin，空持有者与未知摘要分别报错。
7. `TestUnpinRemovesHolder`：按持有者逐个解除，重复解除报未持有。
8. `TestGCOnlyRunsOnUnpinnedInput`：只对未 pin 的产物执行清理，两个无引用 blob 被清，释放字节与代际正确。
9. `TestGCRemovesUnreferenced`：无引用 blob 从条目与统计中移除，重复清理为零且代际继续前进。
10. `TestVerifyReportsAccounting`：两个 blob、两个持有者时重算出的 blob 数、字节、pin 数、引用数与一致性标记正确。
11. `TestStatsCountsActivity`：上传、读取、命中、未命中、pin、unpin、清理与淘汰计数逐项精确，清理后账目归零。
12. `TestConcurrentPutAndGCDoNotPanic`：八路并发上传与清理交错执行，无错误、无崩溃，结束后重算不报错。
13. `TestCacheSnapshotRestoreRebuildsRefs`：快照恢复预算、字节、引用与 pin 标记，代际前进，随后清理只淘汰未 pin 产物。
14. `TestCacheRestoreRejectsUnreadableSnapshot`：空、乱码、错误版本、空预算全部拒绝，现有 blob 与计数不变。
15. `TestRestoreRejectsTruncatedSnapshot`：半截快照、缺少最后一个字节、未闭合的 JSON 全部拒绝。

## 运行

```bash
cd "/mnt/d/CC-领域专项/工作区/batch67-go-new/batch67-go-cas-build-cache-01"
export GOCACHE=/home/admin/.cache/go-build-2p
gofmt -w .
go build ./...
go vet ./...
go test ./... -count=1 -v
```

桩状态下 15 条用例全部失败（15 FAIL / 0 PASS / 0 SKIP），实现完成后应全部通过。
