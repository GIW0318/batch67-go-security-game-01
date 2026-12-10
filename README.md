# batch67-go-game-quest-progress-compaction

本包为 2 分题 A 包，按 15 条测试模板组织。

- 模块路径：`gsb/batch67-go-game-quest-progress-compaction`
- 包名：`task`
- 实现文件：`quest_progress_compaction.go`
- 核心类型：`QuestCheckpointCompactor`
- 用例目录：`tests/`

## 机制

任务进度与检查点压缩共用一个实例。任务定义登记目标步数与奖励；每位玩家按任务保存一条进度，状态依次经过进行中、可领取、已领取或已放弃。每次被接受的开始与推进都会追加一条未处理的进度记录，领取与放弃不追加。检查点动作把某位玩家最旧的若干条进度记录折叠进该玩家的检查点，单轮折叠条数受配置上限约束；整理动作按预算翻看未处理记录，活的进度折入检查点，已终止任务的记录被丢弃。压缩动作移除已领取与已放弃的进度条目、丢弃这些条目的未处理记录，并清理空的玩家记录表，进行中与可领取的条目、其顺序与未处理记录保持不变。进度推进、奖励领取、检查点、整理与压缩共用同一份修订号、代际、预算与记录序列。整个实例可整体保存与恢复，快照对调用方不透明。

## 可观测行为

- 玩家交完任务后奖励被发了两次，货币总额对不上。
- 同一位玩家同时提交同一个任务，两次都提示领取成功。
- 进度记录不多时保存很快，记录一多单次保存明显变慢，内存持续上涨。
- 被放弃和过期的进度一直留在存档里，新任务反而存不进去。
- 整理过进度之后，仍在进行中的任务被跳过，下一步进度对不上。

## 两个目标

- 目标一：同一位玩家对同一个任务只能领取一次奖励，同一份进度只能被结算一次；重复领取、重复提交、已放弃、未知任务与超额领取必须被拒绝且不改变现有进度；推进、放弃、保存与整理之后，剩余任务的先后顺序、进度与人数必须对得上。
- 目标二：五万条进度记录并存时，单次保存与单轮整理的 p99 耗时不高于五毫秒、常驻内存不高于六十四兆、单轮检查与整理比较的记录不超过三十二条；记录再多也不得抬高单次开销。

两个目标互相制约，不得为达成一个牺牲另一个。

## 对外方法

构造函数返回可用对象。`Config`、`Cycle`、`Generation`、`Stats`、`Uncheckpointed`、`Definition`、`Definitions`、`Lookup`、`PlayerProgress`、`ActiveCount` 只读当前状态；`Configure`、`Define`、`Begin`、`Advance`、`Claim`、`Abandon`、`Checkpoint`、`Reconcile`、`Compact`、`CompactPlayer`、`Snapshot`、`Restore` 在桩状态下返回未实现错误。

## 运行

```bash
cd "/mnt/d/CC-领域专项/工作区/batch67-go-3p/batch67-go-game-quest-progress-compaction"
export GOCACHE=/home/admin/.cache/go-build-2p
gofmt -w .
go build ./...
go vet ./...
go test ./... -count=1 -v
```

桩状态下 15 条用例全部失败（15 FAIL / 0 PASS / 0 SKIP），实现完成后应全部通过。
