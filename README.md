# batch67-go-infra-dag-readiness-gate

- 模块路径：`gsb/batch67-go-infra-dag-readiness-gate`
- 包名：`task`
- 实现文件：`dag_readiness_gate.go`
- 核心类型：`DagReadinessGate`
- 用例目录：`tests/`

## 题面

依赖边还没补齐，任务就被记成完成：另加一条依赖之后，先前准备好的完成照样落账，完成计数比真正的完成多一条，随后的就绪名单按旧图给出。取过快照之后又加了依赖边，用这份快照恢复整份成功，边表回到旧样子，已完成的记录却留在新图上，就绪名单与边表对不上。清理回收完成记录时，仍被未完成任务依赖的记录被一并删掉，剩下的任务再也等不到它的完成，就绪人数一直少一个。五万个任务与依赖边并存时，一次就绪判定与一次就绪名单查询从不足一毫秒涨到几十毫秒，常驻内存翻倍，单轮检查的边数随总量上涨。

目标：让依赖边表、完成落账与就绪名单始终共用同一份事实，并能互相核对。目标一：完成检查之后依赖图发生变化，落账必须按当前图重判，依赖未满足的任务不得标记完成；快照之后依赖边表发生变化的，用这份快照恢复必须整份拒绝，且现有任务、边、完成计数与代际逐项不变；清理不得删除仍被未完成任务依赖的完成记录，就绪名单必须与依赖边表逐项一致。目标二：五万个任务与依赖边并存时，一次就绪判定与一次就绪名单查询的 p99 不高于五毫秒，常驻内存不高于六十四兆，单轮就绪检查与清理检查的条数不超过三十二条；每轮清理最多处理配置给定的条数，任务继续增加也不得抬高单次开销。两条验收线互相牵制，任何一边松动都不算过。。

## 机制

依赖就绪门把任务表、依赖边表、完成顺序、两段式完成准备与结构代际放在同一份状态里。任务的状态由直接依赖推导：依赖未完成则等待，依赖全完成且自身未完成则就绪；加边与删边会抬高目标任务的代次和结构代际。一步完成只接受就绪任务并记录完成顺序；两段式完成在准备时记录任务代次与结构代际，提交时按当前边表重新判定，依赖未被满足或任务代次已变则整次拒绝。清理按完成顺序和预算回收完成记录，仍被未完成任务直接依赖的记录一律跳过并计为保留。快照带任务表、边表、完成顺序、准备表与结构代际；快照之后结构代际前移的现场，恢复整份拒绝。

## 对外方法

构造函数返回可用对象。`Config`、`Generation`、`Revision`、`TaskCount`、`EdgeCount`、`CompletedCount`、`ReadyCount`、`WaitingCount`、`PendingCompletions`、`Task`、`Tasks`、`Edge`、`Edges`、`Deps`、`Dependents`、`ReadySet`、`Stats`、`Audit` 只读当前状态；`Configure`、`AddTask`、`AddEdge`、`RemoveEdge`、`Complete`、`BeginComplete`、`CommitComplete`、`AbortComplete`、`Expire`、`Snapshot`、`Restore` 在桩状态下返回未实现错误。

## 运行方式

```bash
cd "/mnt/d/CC-领域专项/工作区/batch67-go-4p/batch67-go-infra-dag-readiness-gate"
export GOCACHE=/home/admin/.cache/go-build-4p
gofmt -w .
go build ./...
go vet ./...
go test ./... -count=1 -v
```

桩状态下 15 条用例全部失败（15 FAIL / 0 PASS / 0 SKIP），实现完成后应全部通过。
