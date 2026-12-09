# batch67-go-game-loot-pity-roll

本批按 15 条测试模板。

- 模块路径：`gsb/batch67-go-game-loot-pity-roll`
- 包名：`task`
- 实现文件：`loot_pity_roll.go`
- 核心类型：`LootPityRoller`
- 用例目录：`tests/`

## 题目

游戏掉落保底与随机抽取账本。每张掉落表登记若干条目，条目有权重与稀有标记，并有一个保底阈值。保底阈值大于零时，未触发保底只在非稀有掉落中按权重抽取；连续未出稀有的次数达到阈值后，下一次判定必定从稀有掉落中按权重抽取，并把连续计数清零。每次判定消耗一次随机数，随机流由构造时的种子确定；从检查点继续之后的掉落序列必须与不中断服务时一致。同一张表的并发判定不得让保底计数多加或漏加。

## 两个目标

目标一：保底在阈值处恰好触发一次并清零重算，检查点继续后不得提前触发、重复触发或改变掉落序列；空表、重复表、非法权重、非法条目与未知表都必须被拒绝且不改变现有账本；每次装回只接受完整可读的内容，拒绝时账本逐项不变。

目标二：每次掉落判定最多消耗一次随机数，单次判定不超过一次内存分配。两个目标互相制约，不得为达成一个牺牲另一个。

## 行为要求

1. 表：身份非空且唯一；条目非空，条目身份唯一，权重为正；至少有一个非稀有条目；保底阈值大于零时至少有一个稀有条目；表数不得超过容量。
2. 判定：未触发保底时只在非稀有条目中按权重抽取，并把连续未出稀有计数加一；连续计数达到阈值时只在稀有条目中按权重抽取，计数清零并记录一次保底触发。
3. 阈值：表未指定阈值时使用配置默认值；查询返回生效阈值与距离下次保底还需要的未出稀有次数。
4. 随机：同一种子与同一张表产生相同序列；每次判定最多取一次随机数，不得为重试多取；判定序号连续递增。
5. 检查点：从检查点继续后的掉落序列与保底进度必须与不中断服务时一致，账本代际前进一步。
6. 并发：同一张表的并发判定每次只增加一次连续未出稀有计数；不同表之间互不干扰。
7. 快照：内容不透明；空、截断或无法解析的内容整次拒绝，拒绝时现有表、保底进度与计数逐项不变。

## 导出接口

```go
NewLootPityRoller(cfg LootConfig) *LootPityRoller
Config() LootConfig
Configure(cfg LootConfig) error
RegisterTable(spec LootTable) error
RemoveTable(tableID string) error
Roll(tableID string) (RollResult, error)
Pity(tableID string) (PityStatus, error)
ResetPity(tableID string) error
Lookup(tableID string) (LootTable, bool)
Stats() LootStats
Generation() uint64
Snapshot() ([]byte, error)
Restore(data []byte) error
```

业务方法在桩状态下全部返回 `errNotImplemented`；构造函数返回可用账本，只读方法返回当前字段或零值。

## 运行

```bash
cd "/mnt/d/CC-领域专项/工作区/batch67-go-2p/batch67-go-game-loot-pity-roll"
export GOCACHE=/home/admin/.cache/go-build-2p
gofmt -w .
go build ./...
go vet ./...
go test ./... -count=1 -v
```

桩状态下 15 条用例全部失败（15 FAIL / 0 PASS / 0 SKIP）。
