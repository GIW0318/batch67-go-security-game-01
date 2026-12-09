# batch67-go-game-loot-cleanup-budget

本包为 2 分题 A 包，按 15 条测试模板组织。

- 模块路径：`gsb/batch67-go-game-loot-cleanup-budget`
- 包名：`task`
- 实现文件：`loot_cleanup_budget.go`
- 核心类型：`LootCleanupBook`
- 用例目录：`tests/`

## 机制

掉落表登记物品槽位与权重；每次掉落进入暂存区时获得一份独立凭据（编号、物品、数量、进入轮次、到期轮次、状态与修订号）。暂存凭据可以被领取、释放，也可以转移到另一张同样登记了该物品的表。到期凭据由带预算的清理轮次回收，每轮只处理配置上限内的候选。表内已经结束的凭据由整理动作从索引中移除，仍可领取的凭据必须原样保留。表的注册、暂存、领取、释放、转移、清理与整理共用同一份暂存索引、轮次与代际。整个实例可以整体保存与恢复，快照对调用方不透明。

## 可观测行为

- 同一份掉落凭据被同时领取，两个请求都得到成功。
- 暂存条目变多后，单轮清理的耗时与占用明显上涨。
- 过期凭据回收之后仍占着暂存名额。
- 整理之后，本来还能领取的凭据查不到。
- 窄输入下清理正常，宽输入下单轮清理变慢。

## 两个目标

- 目标一：同一份凭据只能领取一次；回收、释放、转移与整理之后，仍可领取的凭据不得丢失或复活；非法注册、未知表、未知槽位、超额暂存与重复领取必须被拒绝且不改变现有暂存。
- 目标二：暂存五万到十万条掉落时，单轮清理 p99 不高于五毫秒、常驻内存不高于六十四兆、每条候选判定不超过八次比较；单轮最多翻看三十二条候选，条目继续增加也不得抬高单次开销。

两个目标互相制约，不得为达成一个牺牲另一个。

## 对外方法

构造函数返回可用对象。`Config`、`Cycle`、`Table`、`Tables`、`InspectDrop`、`Pending`、`Stats`、`Generation` 只读当前状态；`Configure`、`AdvanceTo`、`RegisterTable`、`RemoveTable`、`ResizeTable`、`SetShelfLife`、`StageDrop`、`StageDropFor`、`ClaimDrop`、`ReleaseDrop`、`TransferDrop`、`Sweep`、`SweepTable`、`Compact`、`Snapshot`、`Restore` 在桩状态下返回未实现错误。

## 运行

```bash
cd "/mnt/d/CC-领域专项/工作区/batch67-go-3p/batch67-go-game-loot-cleanup-budget"
export GOCACHE=/home/admin/.cache/go-build-2p
gofmt -w .
go build ./...
go vet ./...
go test ./... -count=1 -v
```

桩状态下 15 条用例全部失败（15 FAIL / 0 PASS / 0 SKIP），实现完成后应全部通过。
