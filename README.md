# batch67-go-epoll-registration-01

- 模块路径：`gsb/batch67-go-epoll-registration-01`
- 包名：`task`
- 实现文件：`epoll_registration_generation_gate.go`
- 用例目录：`tests/`

## 题面

接入基于 epoll 的事件分发后，出现一组只在负载升高时才暴露的错乱：同一个描述符在并发注册时被登记成多份，事件被重复投递；复制出的描述符与原件先后关闭后，旧一轮事件带着过期标记仍然命中新登记，甚至落到完全不同的目标上；调整关注事件集合的瞬间，一半事件按旧集合过滤、另一半按新集合过滤，同一个描述符前后结论不一致；登记表被撑到超过四千零九十六项后仍继续增长，事件与登记项对不上号；从快照恢复时遇到重复项或越界项，留下半套登记，恢复前的句柄还能继续收到事件；删除请求晚于过期时把同一位置上的新登记一起清掉，重复删除又报出并不存在的错误。

目标：既要在高并发与恢复交错时守住代际与事件掩码的严格判定，又要在登记表满额与快照往返时保持状态完整，任何一处放宽都不能用另一处的吞吐来交换。目标一：同一描述符二百五十六路并发注册只能有一次成功，其余明确失败；复制与关闭交错后，旧代际事件放行数为零；关注事件集合变更必须整体生效，不出现新旧掩码混合的判定；未登记的事件位与空掩码一律拒绝。目标二：登记表上限四千零九十六项不可突破，满额登记必须明确失败而不是覆盖；快照恢复遇到重复描述符、重复槽位、空掩码或越界槽位时整表回滚，恢复前后的计数与既有登记逐项不变；恢复成功后旧句柄与旧代际全部失效，只有恢复后的新句柄可以命中；过期删除与重复删除必须幂等，不得影响同一槽位上的新登记。

## 用例清单（30）

1. `TestRegisterReturnsTicketWithInitialGeneration` — 登记返回初始代际、容量、版本与计数。
2. `TestRegisterRejectsInvalidFD` — 非正描述符一律拒绝且表不变。
3. `TestRegisterRejectsEmptyAndUnsupportedMask` — 空掩码与未支持位拒绝且不占槽。
4. `TestRegisterRejectsDuplicateFD` — 同一描述符重复登记拒绝，原登记保留。
5. `TestRegisterSameFDConcurrentlyOnlyOneWins` — 256 路并发同 fd 登记只 1 次成功。
6. `TestRegisterRespectsTableCapacity4096` — 4096 项上限内全部成功，第 4097 项拒绝。
7. `TestDupSharesRegistrationOnDistinctFD` — 复制得到不同描述符但共享同一代际。
8. `TestDupRejectsUnknownFD` — 复制未知或已关闭描述符拒绝。
9. `TestCloseKeepsRegistrationWhileAliasRemains` — 关闭原描述符后别名仍可命中。
10. `TestCloseLastBindingRetiresRegistration` — 关闭最后一个绑定后登记退役、旧句柄过期。
11. `TestCloseRejectsUnknownAndRepeatedFD` — 关闭未知与重复关闭拒绝。
12. `TestReopenSameFDBumpsGeneration` — 复用同一描述符重新登记推进代际。
13. `TestRecycledFDOldGenerationMissesNewRegistration` — 复制关闭后旧代际事件不命中新登记。
14. `TestUpdateMaskAdvancesGeneration` — 掩码变更推进代际且旧句柄整体失效。
15. `TestConcurrentUpdateMaskSnapshotStaysConsistent` — 并发掩码变更与快照读取掩码/代际成对一致。
16. `TestUpdateMaskRejectsStaleTicket` — 过期句柄的掩码变更拒绝。
17. `TestUpdateMaskRejectsEmptyMaskAndKeepsOldTicket` — 空掩码变更拒绝且保留旧句柄。
18. `TestGateAllowsSubsetMaskAndReportsDeliveredBits` — 已登记事件位子集放行并回传投递位。
19. `TestGateRejectsStaleGenerationWithMatchingMask` — 掩码完全匹配但代际过期必须拒绝。
20. `TestGateRejectsBitsOutsideRegisteredMask` — 事件位超出登记集合或为空必须拒绝。
21. `TestGateRejectsUnknownSlotAndUnboundFD` — 未知槽位、未绑定描述符与跨槽事件拒绝。
22. `TestGateBatchKeepsOrderAndSingleStamp` — 批量准入保持顺序、单一状态戳与分项计数。
23. `TestGateRejectsPreRestoreTicket` — 恢复前句柄与旧代际全部失效，恢复后句柄可命中。
24. `TestRestoreRejectsDuplicateFDAtomically` — 快照重复描述符整表回滚。
25. `TestRestoreRejectsDuplicateSlotAtomically` — 快照重复槽位整表回滚。
26. `TestRestoreRejectsEmptyMaskAtomically` — 快照空掩码整表回滚且世代不变。
27. `TestRestoreRejectsOutOfRangeEntryAtomically` — 越界槽位、非法描述符、零代际快照整表回滚。
28. `TestRestoreSuccessRebuildsTableAndDropsAliases` — 恢复成功重建登记表并丢弃运行时别名。
29. `TestSnapshotIsSortedAndDetached` — 快照按槽升序且与活表彼此分离。
30. `TestRemoveIsIdempotentForStaleAndDuplicateTickets` — 过期与重复删除幂等，不误删同槽新代际。

其中第 19、20 条是双目标约束用例：任何为降低准入延迟而放宽代际或事件掩码校验的实现都会被判失败。

## 运行方式

```bash
go test ./...
```
