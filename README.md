# batch67-go-dns-answer-cache-01

模块路径：`gsb/batch67-go-dns-answer-cache-01`
包名：`task`
实现文件：`dns_answer_cache.go`
核心类型：`DNSAnswerCache`
用例目录：`tests/`

## 机制

一份按字节预算而不是按条数封顶的 DNS 答案缓存。缓存键由区域、名称和查询类型组成，每条答案记录完整 wire 字节数、TTL 和写入时所属的区域代际。共享状态包括答案表、常驻字节预算、区域代际表、查询租约表和统计。

- 写入时同时校验单条答案上限和常驻字节预算，替换同一键只按新旧 wire 长度之差调整字节数，不会重复计费。
- 每次查询开始时占用一个在途租约，查询返回前无论命中还是未命中都必须释放；在途数量有硬上限。
- 区域切换会把该区域的代际推进一次，并清空该区域的全部答案；旧代际的查询结果不得再写回，旧代际的答案也不得再命中。
- 淘汰按 wire 长度精确归还字节，重复淘汰返回未命中且不会把字节数减成负数。
- 快照以 JSON 载荷包含限额、区域代际、答案、查询记录、在途数量与累计统计；恢复先解码，再做全量校验，任何不一致都整份拒绝并且不改变当前状态。

## 两个目标

- 目标一：命中与拒绝准确。区域切换后旧代际命中为零，查询租约在返回前归还，替换与淘汰的字节账目逐字节闭合，非法快照全部拒绝且当前缓存逐项不变。
- 目标二：常驻字节不超过 64MB，每秒五万次查询的负载下单次查询 p99 不超过 2ms。两个目标互相制约，不得为压低内存放宽代际与租约校验，也不得为追求吞吐牺牲字节账目与恢复一致性。

## 15 条测试覆盖

| # | 测试 | 覆盖点 |
| --- | --- | --- |
| 1 | TestStoreAnswerAccountsNarrowRecords | 窄答案写入、查找、替换后的字节账目 |
| 2 | TestWideAnswerRejectedByPerAnswerCap | 宽答案、空答案、零 TTL 全部拒绝 |
| 3 | TestStoreAnswerCountsResidentBytes | 两条窄答案写入后的常驻字节累加 |
| 4 | TestSetBudgetStoresValue | 调整预算后预算字段生效 |
| 5 | TestResolveMissReturnsOutcome | 未命中查询的 Hit/Wire/Epoch |
| 6 | TestConcurrentResolversShareSingleLeaseSlot | 单租约槽位下 32 路并发查询全部完成且无泄漏 |
| 7 | TestFlushZoneDropsAnswersAndAdvancesEpoch | 无在途查询时切区，答案清空且代际推进 |
| 8 | TestFlushAdvancesZoneEpoch | 写入一条后切区，新答案落在代际 2 |
| 9 | TestEvictReturnsBytesExactlyOnce | 淘汰精确归还字节，重复淘汰不产生负数 |
| 10 | TestEvictRemovesEntry | 淘汰后查找不到且淘汰计数为一 |
| 11 | TestRestoreRejectsMalformedImages | nil、空载荷与坏 JSON 被拒绝且当前状态不变 |
| 12 | TestRestoreReplacesStateAndPreservesAccounting | 合法快照恢复后账目一致、旧状态被替换、载荷隔离 |
| 13 | TestExpiredAnswerMissesUntilEvicted | 时钟前进后 TTL 过期不可见，字节在淘汰前仍占用 |
| 14 | TestStatsCountsEveryResolutionOnce | 每次查询只计一次命中或未命中，查询记录可回查 |
| 15 | TestConcurrentFlushAndResolveClosesCleanly | 查询、切区、恢复并发后账目自洽，租约全部归还 |

其中第 3 条只使用窄 A 记录、不触发宽答案与预算的交叉；第 7 条在完全没有在途查询时切区，属于停在安全侧的擦边输入。

## 运行

```bash
go test ./...
```

测试从模块外部导入实现包：`import impl "gsb/batch67-go-dns-answer-cache-01"`。
