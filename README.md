# batch67-go-game-dungeon-run-checkpoint

- 模块路径：`gsb/batch67-go-game-dungeon-run-checkpoint`
- 包名：`task`
- 实现文件：`dungeon_run_checkpoint.go`
- 核心类型：`DungeonRunCheckpoint`
- 用例目录：`tests/`

## 机制

副本运行检查点账本把逐场副本的楼层进度、检查点历史、暂停恢复租约与队伍索引放在同一份副本记录、同一份代际和同一份回收预算里。每场副本记录编号、队伍、队长、难度、队伍人数、总楼层、当前楼层、状态、登记顺序与登记代际；副本从零层开始，推进一层会提交一份检查点并记录到期日，同一场副本只能按楼层顺序向前推进，清零全部楼层后才能结束。暂停会在最新检查点上放一份有期限的恢复租约，恢复会消费租约并回到进行态，同一份租约只能消费一次。

到期回收按预算逐轮推进，每轮只翻看上限内的检查点记录，把到期的恢复租约转为过期态并把这支队伍卡住的副本转为放弃态。整理只清理已经结束或已经放弃的副本及其检查点，仍在进行或暂停中的副本、检查点顺序、楼层计数与队伍归属必须原样保留。配置变更会推进账本代际，合法快照恢复到新实例后，副本、楼层、检查点、租约、代际与计数都能继续推进。

## 两个目标

目标一：同一场副本在同一时间只能处于一种状态，同一份恢复租约只能消费一次，同一支队伍只能有一场未结束的副本；推进楼层、暂停、恢复、结束与整理之后，楼层进度、检查点顺序、租约状态与队伍归属必须对得上；空标识、重复副本、队伍占用、越界人数、越界楼层、未知检查点与回退日期必须被拒绝且不改变现有记录。

目标二：副本记录达到五万场时，单次推进楼层、单次暂停恢复与单次查询的 p99 不高于五毫秒，常驻内存不高于六十四兆，单次查询的候选比较不超过八次；每轮过期清理最多翻看三十二条记录，记录继续增加也不得抬高单次开销。两个目标互相制约，不得为达成一个牺牲另一个。

## 对外方法

构造函数返回可用对象。`Config`、`Day`、`Generation`、`Run`、`ActiveRun`、`PartyRuns`、`Checkpoint`、`Checkpoints`、`Stats` 只读当前状态；`Configure`、`AdvanceDay`、`StartRun`、`AdvanceFloor`、`Pause`、`Resume`、`Abandon`、`Complete`、`Reclaim`、`Compact`、`Snapshot`、`Restore` 在桩状态下返回未实现错误。

## 运行方式

```bash
cd "/mnt/d/CC-领域专项/工作区/batch67-go-3p/batch67-go-game-dungeon-run-checkpoint"
export GOCACHE=/home/admin/.cache/go-build-2p
gofmt -w .
go build ./...
go vet ./...
go test ./... -count=1 -v
```

桩状态下 15 条用例全部失败（15 FAIL / 0 PASS / 0 SKIP），实现完成后应全部通过。
