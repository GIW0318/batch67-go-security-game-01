# batch67-go-session-lock-table-01

- 模块路径：`gsb/batch67-go-session-lock-table-01`
- 包名：`task`
- 实现文件：`session_lock_table.go`
- 主类型：`SessionLockTable`
- 用例目录：`tests/`

## 机制

会话锁表以一张共享表为核心：每个会话记录持有者、代际、到期时刻与先进先出等待队列，另有一份持有者索引保证一个持有者最多持有一个会话。申请时，空闲或已过期的会话直接授予并生成代际 1；被他人持有时进入队尾并返回位置；同一持有者重复申请同一会话是幂等的，不产生第二条记录，也不改变代际与到期时刻；持有者申请另一个会话被拒绝。

释放只能由当前持有者发起：有等待者时唤醒队首并把持有权交给它、代际自增；没有等待者时删除会话并清理持有者索引。续租只延长到期时刻、不改变代际。转移把持有权交给新持有者、代际自增，并把新持有者从本会话等待队列中移除；转移后原持有者的释放与续租一律拒绝。过期处理对每个到期会话执行同样的唤醒或删除逻辑，并且必须同步清理持有者索引。

快照按会话标识排序；恢复必须全量校验重复会话标识、重复持有者、等待者数量与列表不一致、等待者等于持有者、等待者序号乱序、会话已过期、丢失唤醒计数非零，任一出现都整表拒绝且原状态不变。

## 两个目标

- 目标一（正确性）：六十四路争抢同一会话只授予一次，其余按先后顺序排队且位置不重复；释放必须唤醒队首；转移后原持有者的释放与续租被拒绝；过期同时清理持有者索引；同一持有者重复申请同一会话不产生第二条记录。
- 目标二（硬指标）：六十四路争抢的尾部延迟不超过两毫秒；丢失唤醒数为 0；会话表常驻内存不超过十六兆字节；恢复后的等待队列与持有者索引逐项一致。两个目标互相制约，不得为达成一个牺牲另一个。

## 六样落地

1. 共享状态：`Acquire`、`Release`、`Renew`、`Transfer`、`Expire`、`Query`、`Waiters`、`Snapshot`、`Restore` 读写同一张会话表、同一份持有者索引与同一份计数。
2. 目标二硬指标：会话数、每会话等待者上限、丢失唤醒计数与恢复一致性都在共享表上强制。
3. 生命周期闭环：授予 -> 排队 -> 释放唤醒 -> 转移换代 -> 过期清理 -> 索引同步。
4. 快照自洽：重复会话标识、重复持有者、等待者数量矛盾、过期会话、序号乱序、丢失唤醒计数非零均判非法。
5. 并发写者：64 路并发申请只验证全部成功返回且不 panic，唯一授予与唤醒顺序留在机制要求中。
6. 擦边输入：单线程首次授予、无等待者的释放、合法快照恢复。

## 用例清单（15）

1. `TestConfigureRejectsInvalidBounds` — 非正的会话数、等待者数、默认租期一律拒绝且计数不变。
2. `TestNewTableStartsEmptyAndConfigures` — 构造函数可用、初始表为空、合法配置改写生效。
3. `TestAcquireGrantsFreeSession` — 单线程授予空闲会话，代际、到期时刻与计数正确。
4. `TestAcquireSecondOwnerQueues` — 第二个持有者进入队尾，位置与等待人数正确。
5. `TestAcquireQueuesContenderAndReportsPosition` — 争抢者按先进先出入队、位置稳定、队列满拒绝。
6. `TestReleaseWithoutWaitersPromotesNobody` — 无等待者时释放返回成功但不产生晋升。
7. `TestReleaseRemovesSession` — 释放后会话不再可见。
8. `TestReleaseRejectsWrongOwner` — 非持有者释放与未知会话分别拒绝且状态不变。
9. `TestTransferMovesOwnership` — 转移后持有者与代际更新。
10. `TestTransferRejectsBusyTargetAndRemovesWaiter` — 转移给已持有会话者拒绝；转移给本会话等待者会摘除等待项。
11. `TestRenewExtendsLeaseAndRejectsWrongOwner` — 续租延长到期时刻、代际不变，非持有者与非法租期拒绝。
12. `TestExpireRemovesSession` — 无等待者时过期删除会话。
13. `TestExpireWithoutWaitersDropsSessionAndOwnerIndex` — 无等待者时过期删除会话，原持有者可立即申请新会话。
14. `TestRestoreAcceptsValidSnapshotAndRejectsMalformed` — 快照分离、合法恢复重建持有者，重复会话标识与空标识整表回滚。
15. `TestConcurrent64WayDoesNotPanic` — 64 路并发申请全部成功返回且不 panic。

其中第 3、14 条是擦边用例：单线程授予与合法快照恢复都停在安全侧；第 4、6、7、9、12、15 条同样只覆盖安全侧路径，不触碰唤醒、旧持有者与等待者丢失的缺陷交互。

## 运行方式

```bash
go test ./... -count=1 -v
```
