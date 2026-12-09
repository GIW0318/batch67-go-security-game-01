# batch67-go-game-matchmaking-compaction

本包为 2 分题 A 包，按 15 条测试模板组织。

- 模块路径：`gsb/batch67-go-game-matchmaking-compaction`
- 包名：`task`
- 实现文件：`matchmaking_compaction.go`
- 核心类型：`MatchmakingCompactionQueue`
- 用例目录：`tests/`

## 机制

匹配队列按评分区间分桶，每个桶保存到达顺序。每张票据登记编号、玩家、评分、序号、进入轮次、到期轮次与状态；同一名玩家同时只能持有一张有效票据。配对从桶内最旧的两张等待票据开始，配对成功后两张票据进入预留态，确认后结算，放弃后按原顺序回到桶内。到期票据由带预算的回收轮次移出队列，每轮只处理配置上限内的候选。整理动作移除空桶与终态票据记录，等待与预留中的票据、到达顺序和编号序列必须原样保留。入队、取消、续期、配对、确认、放弃、回收与整理共用同一份票据索引、桶索引、序号与代际。整个实例可以整体保存与恢复，快照对调用方不透明。

## 可观测行为

- 同一位玩家同时进了两次队列，随后同时出现在两场对局里。
- 队列人数变多后，单次配对明显变慢，内存跟着上涨。
- 过期票据一直留在队列里，新玩家排不进来。
- 整理之后，原本排在前面的等待者被跳过。
- 同一张票据被两场对局同时选中。

## 两个目标

- 目标一：同一名玩家同时只能有一张有效票据，同一张票据只能产出一场对局；取消、回收、放弃对局与整理之后，剩余等待者的先后顺序与人数必须对得上；非法标识、未知票据、重复票据、超额入队与越界评分必须被拒绝且不改变现有队列。
- 目标二：队列五万到十万张票据时，单次配对与单轮回收的 p99 不高于五毫秒、常驻内存不高于一百二十八兆、每个候选比较不超过八次；单次配对最多比较三十二个候选，单轮回收最多翻看三十二张票据，票据继续增加也不得抬高单次开销。

两个目标互相制约，不得为达成一个牺牲另一个。

## 对外方法

构造函数返回可用对象。`Config`、`Cycle`、`Lookup`、`PlayerTicket`、`Bucket`、`Buckets`、`Peek`、`Pending`、`Stats`、`Generation` 只读当前状态；`Configure`、`AdvanceTo`、`Enqueue`、`Cancel`、`Renew`、`Match`、`Confirm`、`Abort`、`Reclaim`、`Compact`、`CompactBucket`、`MoveTicket`、`Snapshot`、`Restore` 在桩状态下返回未实现错误。

## 运行

```bash
cd "/mnt/d/CC-领域专项/工作区/batch67-go-3p/batch67-go-game-matchmaking-compaction"
export GOCACHE=/home/admin/.cache/go-build-2p
gofmt -w .
go build ./...
go vet ./...
go test ./... -count=1 -v
```

桩状态下 15 条用例全部失败（15 FAIL / 0 PASS / 0 SKIP），实现完成后应全部通过。
