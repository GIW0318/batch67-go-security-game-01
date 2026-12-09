# batch67-go-safety-vuln-21

模块路径：`gsb/batch67-go-safety-vuln-21`
包名：`task`
实现文件：`graphql_cost_gate.go`
用例目录：`tests/`

## 题面

GraphQL 批量查询接口上线后，同一客户端把一个窗口内的多条查询打包提交，前置只按单条估算。别名把同一字段写成十几份、片段被反复展开后实际成本翻了几十倍仍被放行；片段之间形成循环或层层嵌套，解析长时间不返回；分页参数借变量默认值放大页大小，批量合计早已越过窗口预算却仍逐条放行。并发升高时，同一客户端的成功次数超过预算上限，全局额度也被少数客户端吃光；持久化查询缓存里同一个标识被换成不同正文，旧代际仍能命中；快照恢复中途失败后，已用预算、窗口起点与缓存代际和恢复点对不上。

目标一：深度上限 16、复杂度预算 10000，任何别名放大、片段循环、片段嵌套过深与展开放大都要拒绝，并给出字段路径与行列；批量请求整批原子预留，任一查询或合计超限则整批拒绝；256 路并发下同一客户端的成功总量只到预算上限，每客户端窗口预算与全局上限均为 10000，额度耗尽明确拒绝；同一标识更换正文必须拒绝，旧代际不得命中；快照恢复失败要原子回滚，恢复后预算、窗口与缓存代际逐项一致。目标二：单次准入 p99 不超过 5 毫秒，连续运行无崩溃、无死锁、无结果串扰，语法错误、深度边界、别名边界、分页边界与缺省变量等输入不退化。两项须同时达标，不得为降低时延而放宽任一检查，也不得牺牲稳定性；只读源码不足以判断，必须以实际运行结果为准。

## 测试清单（1–30）

1. `TestCompileMetricsFingerprint`：基础指标、逐字段成本与空白无关指纹。
2. `TestVariableDefaultOverrideAndMissing`：变量默认值、显式覆盖、缺失变量与指纹差异。
3. `TestInvalidQueryFormsRejected`：语法错误、重复指令与字节上限。
4. `TestDepthBoundaryAndDeepestPath`：深度 16 放行、17 拒绝并定位最深层字段。
5. `TestComplexityBoundaryAndExplainMultiplier`：复杂度 10000 边界与列表乘数展开。
6. `TestPaginationBoundaryAndLocation`：分页上限、非法 first/last 与字段行列定位。
7. `TestFragmentCycleRejected`：互环与自环片段，Admit 报告片段拒绝并计数。
8. `TestFragmentChainDepthRejected`：8 层片段链放行、9 层按嵌套深度拒绝。
9. `TestFragmentExpansionAmplificationRejected`：63 次展开放行、127 次展开与 5 次同片段展开拒绝。
10. `TestFragmentExpansionCostAccounted`：每次片段展开重复计费，4 份放大越过复杂度。
11. `TestAliasFanoutRejected`：同一字段 5 个别名拒绝、4 个放行。
12. `TestAliasTotalLimitRejected`：别名总量 65 拒绝、64 放行。
13. `TestAliasAmplifiedCostRejected`：别名列表成本独立累计，3 份超限、2 份边界放行。
14. `TestVariableDefaultAmplificationRejected`：默认分页放大到 10100 拒绝，显式缩小后放行。
15. `TestBatchAggregateBudgetAtomic`：批量合计超预算在越界下标拒绝且不预留。
16. `TestBatchAliasFailureAtomic`：批量中一个别名超限导致整批拒绝且预算不变。
17. `TestBatchSizeAndVariablesValidation`：批量条数、空批量、变量切片形状与 nil 变量。
18. `TestSetLimitsStatsAndReset`：配置校验、分类计数、重置保留配置/字段表/缓存。
19. `TestConcurrent256StopsAtClientBudget`：256 路并发恰好放行到客户端 10000 预算。
20. `TestGlobalWindowBudgetCapAndRefill`：两客户端共同受全局 10000 封顶，窗口补充后恢复。
21. `TestConcurrentCompileStable256`：256 路并发编译指标与指纹稳定。
22. `TestBudgetExhaustionRefillAndStaleTick`：预算耗尽明确拒绝、窗口补充、回退逻辑时间拒绝。
23. `TestLatencyP99AndAmplificationGuard`：双目标制约，p99 不超过 5 毫秒且深度/别名检查不得放宽。
24. `TestPersistedRegisterAndAdmit`：持久化查询登记、代际 1 准入与指纹一致。
25. `TestPersistedSameIDDifferentBodyConflict`：同标识同正文幂等、不同正文冲突且不覆盖。
26. `TestPersistedStaleGenerationRejected`：失效后代际递增，旧代际与未知标识拒绝。
27. `TestPersistedBodyMismatchRejected`：客户端正文与缓存正文不同按污染拒绝，空白差异放行。
28. `TestPersistedCacheSnapshotRoundTrip`：快照恢复正文与代际，丢弃快照后登记的条目。
29. `TestSnapshotRestoreAtomicRollback`：损坏与截断快照不改状态，成功恢复整体回滚。
30. `TestSnapshotRestoreFullConsistency`：恢复后客户端预算、窗口起点、全局预算与缓存代际逐项一致。

## 新增难点

1. 片段循环、递归深度与展开放大三道闸：互环/自环、9 层链、127 次分支展开全部拒绝，且每次展开重复计入成本。
2. 别名放大与批量原子性：同字段 5 别名、别名总量、别名列表成本、变量默认值放大，以及批量任一成员失败整批不预留。
3. 256 路并发预算：同一客户端恰好放行到 10000，客户端窗口与全局 10000 双层封顶，耗尽后明确拒绝。
4. 持久化查询缓存：同标识不同正文冲突、正文污染、缓存代际与旧代际拒绝。
5. 快照恢复：损坏/截断快照原子回滚，恢复后预算、窗口起点、全局额度与缓存代际逐项一致。

## 运行方式

```bash
go test ./...
```
