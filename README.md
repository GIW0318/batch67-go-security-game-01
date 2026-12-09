# batch67-go-safety-vuln-22

模块路径：`gsb/batch67-go-safety-vuln-22`
包名：`task`
实现文件：`websocket_deflate_bomb_gate.go`
用例目录：`tests/`

## 题面

线上长连接网关启用压缩扩展后，单条消息的压缩负载只有几百字节，解压后却膨胀到数十兆，接收协程内存一路飙升；把一条消息拆成上百个碎片后，逐片校验都正常，整条消息的累计比例和碎片数量却无人兜底。同一连接连续消息沿用压缩字典，重置之后旧字典仍在参与解压；方向不同的上下文互相牵连，窗口位在消息中途被改写也无人拦截。连接持续传输后累计解压量悄悄越过预算，新连接与旧连接互相顶替。快照写入中途失败后，已用配额、上下文代数与在途消息计数被改坏，恢复点与现场逐项对不上。

目标一：准入判定准确，解压后与压缩前比例上限 100:1，单条消息解压上限 1 MiB，单连接累计解压预算耗尽即拒绝，单条消息碎片上限 64，第 65 个碎片、零长度碎片、重复结束帧与迟到释放都必须给出确定结果且状态不回退；旧字典参与解压、方向不符与窗口位越界必须拒绝，压缩炸弹拒绝率 100%；256 路并发消息线性化，同一连接同一时刻只推进一条消息，连接配额 4096 不得超发；快照失败必须原子回滚，恢复后配额、上下文代数与在途消息计数逐项一致。目标二：在线性能与稳定性，单次消息准入 p99 耗时不超过 5 毫秒，连续运行无崩溃、无死锁、无计数漂移，上述边界输入不退化。两者必须同时达标，为降低时延而放宽压缩比或窗口校验不可接受。

## 用例清单（1–30）

01. `TestDefaultEnvelopeAndInitialLease`：默认比例、1 MiB、64 碎片、4096 配额、8 MiB 预算、15 位窗口与初始代际 1。
02. `TestConfigDefaultsAndInvalidEnvelope`：零值配置取默认，负值与越界窗口返回无效配置。
03. `TestAdmitReleaseAndLateStaleLease`：准入、释放、重复释放与同一标识重 admit 后的迟到释放。
04. `TestRatioBoundaryExactAndOver`：单消息比例恰为 100:1 放行，超出 1 字节拒绝。
05. `TestDecompressedBoundaryExactAndOver`：单消息解压恰为 1 MiB 放行，超出 1 字节拒绝。
06. `TestCumulativeStairStepBomb`：两片各自接近上限、累计比例越界的阶梯炸弹。
07. `TestWindowBitsPerConnectionAndEnvelope`：9 位连接、越界窗口配置、帧窗口超过租约与更小窗口固定。
08. `TestWindowChangeMidMessageRejected`：同一消息内窗口位变大或变小均拒绝，稳定窗口放行。
09. `TestBombPatternsRejectedAtOneHundredPercent`：零长度、零压缩、高比例、深比例、阶梯、碎片扇出、窗口越界全部拒绝，拒绝率 1.0。
10. `TestConnectionBudgetExhaustionAndReset`：单连接累计预算耗尽拒绝，恰好用满放行，上下文重置不回填预算。
11. `TestContextTakeoverDictionaryReuse`：接管连接跨消息复用字典并计数，字节不因重复压缩去重。
12. `TestResetContextStalesRetainedDictionary`：重置后旧租约与旧字典代际均失效，新代际字典可用。
13. `TestNoContextTakeoverDiscardsDictionary`：关闭接管时每条消息后丢弃字典并推进代际，任何字典引用被拒绝。
14. `TestDirectionIndependentContexts`：出站重置不影响入站消息，出站碎片被拒，入站与出站代际各自推进。
15. `TestInboundResetBlockedWhileInflight`：入站在途时禁止入站重置，出站重置可独立完成。
16. `TestFragmentLimitSixtyFourAndSixtyFive`：第 64 片放行，第 65 片拒绝且消息判定保持拒绝。
17. `TestZeroLengthAndNegativeMeasurements`：零长度、零压缩、负值均判为测量异常且毒化当前消息，零输出刷新片放行。
18. `TestDuplicateFinalFramesDoNotRegress`：重复结束帧与结束后追加被拒，只统计首片，二次结束与结束后中止报错。
19. `TestPoisonedMessageStickyState`：拒绝后状态不回退，判定保留首个原因，连接可开始下一条干净消息。
20. `TestReleaseInflightAndLateRelease`：在途消息存在时释放被拒，结束后释放成功，旧租约不能释放新 admit。
21. `TestConcurrent256ConnectionsLinearized`：256 个连接各一条消息并发准入，全部放行且计数准确。
22. `TestConcurrent256SameConnectionSingleTxn`：同一连接 256 路并发开始，仅 1 条成功、255 条忙碌。
23. `TestConnectionQuota4096`：配额恰好 4096，超发拒绝，释放后可复用槽位且累计签发数正确。
24. `TestConcurrentBudgetExhaustion`：64 个连接并发各发三条消息，前两条放行、第三条按预算拒绝。
25. `TestSnapshotRestoreItemByItem`：恢复后逐连接核对代际、窗口、字节、预算与在途标记，并验证配额与旧租约。
26. `TestRestoreFailureAtomicRollback`：校验和、重复标识、负值、窗口、代际、预算与在途计数等十二类坏快照均整体回滚。
27. `TestRestoreInflightCounterConsistency`：在途消息快照恢复后计数一致，头部与连接标记不一致的快照被拒。
28. `TestSnapshotBudgetContinuity`：恢复后累计预算从快照值继续扣减，越界与负预算快照被拒。
29. `TestAdmissionP99Under5ms`：2000 次消息准入 p99 不超过 5 毫秒。
30. `TestDualObjectiveSafetyAndLatency`：有效消息、比例炸弹与窗口炸弹混合并发，p99 不超 5 毫秒且两类炸弹按原原因 100% 拒绝；任何为降时延而放宽校验的实现都会暴露。

以上 30 条用例各自构造独立闸门，不使用共享状态；实现文件为桩时 30 条全部失败，无跳过。

## 运行方式

```bash
gofmt -l .
go build ./...
go vet ./...
go test ./... -count=1 -v
```
