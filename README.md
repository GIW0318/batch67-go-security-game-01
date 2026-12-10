# batch67-go-infra-barrier-epoch-ledger

- 模块路径：`gsb/batch67-go-infra-barrier-epoch-ledger`
- 包名：`task`
- 实现文件：`barrier_epoch_ledger.go`
- 核心类型：`EpochBarrier`
- 用例目录：`tests/`

## 题面

屏障换代之后，旧代际的到达仍被计入新屏障，新代际尚未到齐就被判定完成。同一成员在同一代际连按两次到达，两次都被计入，两名成员的屏障被一名成员提前触发。取出一次到达名单并在返回的名单上改写一个名字，再查该成员是否到达，结果跟着变了，调用方改过的名单让内部集合少了人。五万条到达记录并存时，一次封存从不足一毫秒涨到几十毫秒，常驻内存翻倍，单轮封存处理不完积压的历史记录。

目标：让屏障代际、到达集合、历史记录与封存进度始终共用同一份事实，任何时刻都能互相核对。目标一：换代后旧代际的到达一律不得计入，同一成员在同一代际只能计一次；屏障不得被重复到达或旧到达提前触发；到达名单对调用方只读，回写名单不得改变内部到达集合；空标识、未知代际、重复到达、已封存代际的到达、未到齐就换代与超出记录容量一律拒绝，且不改变代际、到达集合与计数；换代、封存、恢复与查询之后，代际、到达人数、期望人数与记录数必须逐项对上。目标二：五万条到达记录并存时，一次封存的 p99 压在五毫秒以内，常驻内存压在六十四兆以内，单轮封存最多处理配置给定的历史记录条数，记录再多也不得抬高一次封存的开销。功能与预算彼此咬合，缺一项就不能通过。

## 机制

屏障把代际、当前代际的到达集合、全量到达记录、已封代际摘要与操作计数放在同一份状态和同一个临界区里。到达必须带上当前代际，同一代际内按成员去重；到达只记入当前代际与历史记录，不推进代际。换代要求本代到齐或已封存，换代时保留本代摘要、清空到达集合并把代际推进一步。封存停止本代接收新的到达，同时按配置预算从最老的已封代际开始压缩历史记录；封存本身不推进代际，已封代际摘要始终保留。等待只报告当前到达数、期望数与是否到齐，不阻塞。整个过程可整体导出与恢复，恢复后代际只前进不回退，导出内容对调用方不透明。

## 对外方法

构造函数返回可用对象。`Config`、`Generation`、`Expected`、`Sealed`、`ArrivalCount`、`Complete`、`RecordCount`、`PendingRecords`、`WorkerCount`、`SealedEpochCount`、`Stats`、`Arrived`、`Arrivals`、`Workers`、`Wait`、`EpochRecords`、`SealedEpochs` 只读当前状态；`Audit`、`Configure`、`Arrive`、`Advance`、`Seal`、`Reset`、`Snapshot`、`Restore` 在桩状态下返回未实现错误。

## 运行方式

```bash
cd "/mnt/d/CC-领域专项/工作区/batch67-go-4p/batch67-go-infra-barrier-epoch-ledger"
export GOCACHE=/home/admin/.cache/verify-bel
gofmt -w .
go build ./...
go vet ./...
go test ./... -count=1 -v
```

桩状态下 15 条用例全部失败（15 FAIL / 0 PASS / 0 SKIP），实现完成后应全部通过。
