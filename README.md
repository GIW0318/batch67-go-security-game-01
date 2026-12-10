# batch67-go-infra-replication-slot-retention

- 模块路径：`gsb/batch67-go-infra-replication-slot-retention`
- 包名：`task`
- 实现文件：`replication_slot_retention.go`
- 核心类型：`SlotRetentionLedger`
- 用例目录：`tests/`

## 题面

取过快照之后，保留的写入区间被回收到快照起点之后，用这份旧快照恢复仍然整份成功，恢复出来的槽位指向一段已经没有内容的区间，后续推进把确认位点记在了一段不存在的区间上。同名槽删掉再建之后，早先发出的句柄照样能推进位点，新槽的确认位点被旧代际的推进覆盖，槽表里同名槽的当前代际对不上。查看槽位清单时，调用方改一改拿到的条目，账里的确认位点和排序就跟着变，清单人数与保留区间表也对不上。五万条槽位记录并存时，一次位点推进与一次清单查看从不足一毫秒涨到几十毫秒，常驻内存翻了一倍以上，单轮回收检查的区间数随记录总量上涨。

目标：让复制槽的确认位点、保留区间与槽表始终共用同一份事实，并能互相核对。目标一：快照引用的区间被回收之后，用这份快照恢复必须整份拒绝，且现有槽位、保留区间、保留起点与代际逐项不变；同名槽重建必须换代，旧代际句柄上的推进与删除一律拒绝；槽位清单与保留区间表必须逐项对得上，清单只能被读出、不能被改写。目标二：五万条槽位记录并存时，一次位点推进与一次清单查看的 p99 不高于五毫秒，常驻内存不高于六十四兆，单轮回收检查的区间不超过三十二条；每轮回收最多处理配置给定的段数，记录继续增加也不得抬高单次开销。两项目标彼此咬合，验收时两条验收线同时兑现才算完成，单看一边不作数。

## 机制

复制槽保留账本把槽表、保留的写入区间、保留起点、写入末端与代际放在同一份状态里。建槽在写入末端开一个槽并记下代际；推进把确认位点前移，越过写入末端时追加一段保留区间；两段式推进先占一个准备位，提交时按当前槽代际、当前确认位点与当前保留起点重判。回收按预算从最老的区间开始丢弃，保留起点随最后一个被丢弃区间的末端前移。删除槽再以同名建槽换代，旧代际句柄一律失效。整体快照带上槽表、区间表、起点、末端、代际与计数；快照引用的起点早于当前保留起点时整份拒绝。

## 对外方法

构造函数返回可用对象。`Config`、`Generation`、`RetainedFrom`、`LogEnd`、`SlotCount`、`PendingAdvances`、`Slots`、`Slot`、`SlotView`、`Segments`、`RetainedBytes`、`Stats`、`Reconcile` 只读当前状态；`Configure`、`CreateSlot`、`DropSlot`、`Advance`、`BeginAdvance`、`CommitAdvance`、`AbortAdvance`、`Recycle`、`Reset`、`Snapshot`、`Restore` 在桩状态下返回未实现错误。

## 运行方式

```bash
cd "/mnt/d/CC-领域专项/工作区/batch67-go-4p/batch67-go-infra-replication-slot-retention"
export GOCACHE=/home/admin/.cache/go-build-4p
gofmt -w .
go build ./...
go vet ./...
go test ./... -count=1 -v
```

桩状态下 15 条用例全部失败（15 FAIL / 0 PASS / 0 SKIP），实现完成后应全部通过。
