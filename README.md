# batch67-go-infra-disk-slot-allocator

- 模块路径：`gsb/batch67-go-infra-disk-slot-allocator`
- 包名：`task`
- 实现文件：`disk_slot_allocator.go`
- 核心类型：`DiskSlotAllocator`
- 用例目录：`tests/`

## 题面

槽位上限从十六收到二之后，本来挂着的四块盘被悄悄摘掉两块，随后的快照再恢复，恢复出来的挂载只剩两块，槽位表与句柄表对不上。卸载之后拿旧代际的挂载句柄再挂一次，仍然成功，两块盘抢同一个槽位，槽位表里同一个槽位出现两个归属。槽位视图的遍历顺序一会儿按槽号一会儿按登记顺序，重复挂载之后同一块盘在视图里出现两次，视图条目还能被调用方改写。四万条槽位记录并存时，一次挂载与一次槽位遍历从不足一毫秒涨到几十毫秒，常驻内存翻倍，单轮清理检查的句柄数随总量上涨。

目标：让槽位表、挂载句柄与盘片清单始终共用同一份事实，并能互相核对。目标一：槽位上限收缩必须被接受且已挂载盘一块不丢，自产快照必须被恢复路径接受；旧代际挂载句柄与超过上限的新挂载一律拒绝；槽位视图必须按槽号升序遍历、同一块盘只出现一次，且只能被读出、不能被改写。目标二：五万条槽位记录并存时，一次挂载与一次槽位遍历的 p99 不高于五毫秒，常驻内存不高于六十四兆，单轮清理检查的句柄不超过三十二个；每轮清理最多处理配置给定的句柄数，记录继续增加也不得抬高单次开销。两个目标互相咬合，单独达标不算数，验收必须两条阈值同时满足且不互相让步。

## 机制

磁盘槽位分配器把槽位表、已登记盘表、挂载句柄代际、准备挂载表与代际放在同一份状态里。登记给出盘句柄代际；挂载取上限以下最低的空闲槽位；两段式挂载在准备阶段记下盘代际与候选槽位，提交时按当前盘代际与当前槽位表重判。卸载释放槽位、抬高盘代际并留下待清理句柄记录，清理按预算回收。槽位上限收缩被接受，已挂载盘全部保留，超过上限的新挂载一律拒绝。快照带上槽位表、盘代际、挂载与计数；恢复必须接受挂载数超过上限的自产快照。

## 对外方法

构造函数返回可用对象。`Config`、`Generation`、`SlotLimit`、`SlotCount`、`UsedSlots`、`FreeSlots`、`Disks`、`Disk`、`SlotView`、`Mounts`、`MountOf`、`PendingAttaches`、`Stats`、`Reconcile` 只读当前状态；`Configure`、`Register`、`Attach`、`BeginAttach`、`CommitAttach`、`AbortAttach`、`Detach`、`Evict`、`Reset`、`Snapshot`、`Restore` 在桩状态下返回未实现错误。

## 运行方式

```bash
cd "/mnt/d/CC-领域专项/工作区/batch67-go-4p/batch67-go-infra-disk-slot-allocator"
export GOCACHE=/home/admin/.cache/go-build-4p
gofmt -w .
go build ./...
go vet ./...
go test ./... -count=1 -v
```

桩状态下 15 条用例全部失败（15 FAIL / 0 PASS / 0 SKIP），实现完成后应全部通过。
