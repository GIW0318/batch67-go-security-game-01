# batch67-go-quic-credit-ledger-01

模块路径：`gsb/batch67-go-quic-credit-ledger-01`
包名：`task`
实现文件：`quic_stream_credit.go`
核心类型：`QUICStreamCreditLedger`
用例目录：`tests/`

## 机制

一份 QUIC 连接信用账本。共享状态包括连接信用池（上限与已用）、流表（流标识到状态、剩余信用、预留额度、开流代际与时钟）、已关闭与已重置流的墓碑集合、账本代际和累计统计。

- 开流时从连接信用池一次性预留一整个流窗口；发送只扣减流窗口，不再改动连接信用池；接收把信用退回流窗口，且不得超过预留窗口。
- 关闭或重置必须把连接预留和剩余流信用各归还一次，随后流标识被永久退休，既不能重开也不能继续发送或接收。
- 关闭与重置并发时只能有一个成功，另一个返回已关闭或已重置，账本不得出现负数或双份归还。
- 恢复快照时按开放流的预留额度重新计算连接已用，而不是信任快照里的已用字段；成功恢复还会把账本代际推进一，恢复前的代际值全部过期。
- 快照拒绝重复流标识、已关闭流仍带信用、预留与配置窗口不一致、信用超过预留、已用超过上限、已用与开放流预留之和不符、开流代际或时钟超前、统计与载荷分裂等情况，失败时当前账本逐项不变。

信用漂移定义为连接已用减去全部开放流预留之和，任何时刻都必须为零。

## 两个目标

- 目标一：每次关闭或重置把流信用与连接信用各归还一次，关闭后的发送一律拒绝，已关闭的流标识不得重开，信用漂移始终为零，非法备份全部拒绝且当前账本逐项不变。
- 目标二：账本常驻内存不超过 32MB，开流处理能力不低于每秒两万次，归还后的额度必须能立即被新流使用。两个目标互相制约，不得为压低内存跳过状态检查，也不得为追求开流速度放宽双归还与恢复校验。

## 15 条测试覆盖

| # | 测试 | 覆盖点 |
| --- | --- | --- |
| 1 | TestConfigExposesMandatoryBounds | 限额硬上限、空账本状态、时钟单调 |
| 2 | TestOpenStreamReservesConnectionCredit | 开流预留整窗信用、重复与非法标识 |
| 3 | TestOpenStreamEnforcesConnCreditAndTableCap | 连接额度耗尽与流表上限，墓碑占槽 |
| 4 | TestSendDebitsStreamCreditWithoutTouchingConnUsed | 发送只扣流窗口，超额与非法数量拒绝 |
| 5 | TestReceiveReturnsStreamCreditUpToCeiling | 接收归还流信用且不超过预留窗口 |
| 6 | TestCloseMarksStreamClosed | 关闭后流状态为 closed |
| 7 | TestCloseThenOpenUnrelatedStream | 关闭一条流后另一条未关闭流继续发送 |
| 8 | TestSendOnUnknownStreamRejected | 未知流发送返回未找到 |
| 9 | TestResetMarksStreamReset | 重置后流状态为 reset |
| 10 | TestConcurrentCloseAndResetDoNotPanic | 并发关闭与重置不 panic，流状态终结 |
| 11 | TestReopenClosedStreamRejected | 已关闭与已重置的流标识永久退休 |
| 12 | TestRestoreRejectsMalformedImages | 重复标识、已关闭带信用、代际矛盾、统计分裂等全部拒绝 |
| 13 | TestRestoreKeepsStreamTable | 合法快照恢复后流数量与快照一致 |
| 14 | TestCreditDriftStaysZeroAcrossManyCycles | 8 路并发 2400 轮开流关流后漂移为零、计数精确 |
| 15 | TestSnapshotCarriesClockAndLedgerState | 快照携带时钟、代际与账目，恢复后深拷贝隔离 |

其中第 6 条只对单条流做一次普通关闭、没有并发重置；第 13 条只构造合法快照，属于停在安全侧的擦边输入。

## 运行

```bash
go test ./...
```

测试从模块外部导入实现包：`import impl "gsb/batch67-go-quic-credit-ledger-01"`。
