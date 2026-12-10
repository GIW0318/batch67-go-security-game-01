# batch67-go-security-hsm-slot-allocation

- 模块路径：`gsb/batch67-go-security-hsm-slot-allocation`
- 包名：`task`
- 实现文件：`hsm_slot_allocation.go`
- 核心类型：`HSMSlotAllocator`
- 用例目录：`tests/`

## 题面

槽位分配到第二十个之后把槽位上限收到十六，配置入口直接拒绝，要求先释放四个句柄；按收缩后的上限导出的快照，用同一个实例的恢复入口导入也被拒，恢复后槽位表与句柄表的对应关系还会错位。同一个句柄重复申请槽位时虽然回了拒绝，空闲槽位却少了一个，后续句柄拿到的槽位号整体后移；句柄释放后下一轮回收就把槽位重新发出去，约定的隔离轮次像没生效。几万个句柄与槽位并存时，一次分配与一次按状态取句柄名单从不足一毫秒涨到几十毫秒，常驻内存随条目线性上涨。

目标：让槽位分配、句柄释放、隔离回收、配额收缩与快照恢复始终共用同一份槽位事实，并能互相核对。目标一：槽位上限收缩到已分配数以下时必须被接受，已分配槽位与句柄的对应关系不得丢失；自身产生的快照必须能被自身的恢复入口接受，恢复后槽位表、句柄表与待回收数量逐项一致；重复分配、未释放句柄复用、隔离期未满复用、未知句柄、槽位或句柄容量耗尽、未知计划与过期计划一律拒绝，且现有槽位、句柄、计数与代际不变。目标二：五万个句柄与槽位并存时，一次分配与一次按状态取句柄名单的 p99 压在五毫秒以内，常驻内存压在六十四兆以内，单次查询比较的句柄不超过三十二个；每轮回收最多处理配置给定的槽位数，条目再多也不得抬高单轮开销。两项目标彼此咬合，验收时功能与预算必须同时成立，任何一边松动都不算通过。

## 机制

槽位分配器把设备槽位表、密钥句柄表与两段式分配计划放在同一个修订号和同一个代际里。槽位按编号从一到上限排列，分配取编号最小的空闲槽位；句柄在活动期间独占一个槽位。释放后槽位进入隔离，必须经过配置给定的回收轮次才回到空闲池，句柄在这期间保留已释放墓碑并拒绝复用。两段式分配先占住最小空闲槽位并记录当时的修订号，提交时修订号已变则拒绝，放弃则把槽位还回空闲池。回收每轮推进一次轮次号，按预算检查隔离槽位并回收到期项，只有真正回收才推进代际。配额收缩允许槽位上限低于现有已分配数，只约束后续分配。整个实例可整体保存与恢复，快照对调用方不透明。

## 对外方法

构造函数返回可用对象。`Config`、`Generation`、`Round`、`Stats`、`SlotCount`、`AllocatedCount`、`FreeCount`、`QuarantinedCount`、`Slot`、`Slots`、`SlotsByState`、`Handle`、`Handles`、`HandlesByState`、`PendingReclaim`、`PendingPlans` 只读当前状态；`Allocate`、`BeginAllocation`、`CommitAllocation`、`AbortAllocation`、`Release`、`Sweep`、`Configure`、`Snapshot`、`Restore`、`Audit` 在桩状态下返回未实现错误。

## 运行方式

```bash
cd "/mnt/d/CC-领域专项/工作区/batch67-go-4p/batch67-go-security-hsm-slot-allocation"
export GOCACHE=/home/admin/.cache/verify-hs
gofmt -w .
go build ./...
go vet ./...
go test ./... -count=1 -v
```

桩状态下 15 条用例全部失败（15 FAIL / 0 PASS / 0 SKIP），实现完成后应全部通过。
