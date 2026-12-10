# batch67-go-game-world-boss-damage-ledger

- 模块路径：`gsb/batch67-go-game-world-boss-damage-ledger`
- 包名：`task`
- 实现文件：`world_boss_damage_ledger.go`
- 核心类型：`WorldBossDamageLedger`
- 用例目录：`tests/`

## 机制

世界 BOSS 伤害账本把 BOSS 血量、玩家伤害、参与者人数、排名索引与结算发奖放在同一份 BOSS 记录、同一份代际和同一份序号里。每只 BOSS 登记最大血量与每名参与者的奖励单位，玩家第一次命中时加入该 BOSS 并留下加入顺序，之后每次命中累加伤害、命中次数与总伤害；单次伤害有上限，同一名玩家对同一只 BOSS 的累计伤害也有上限。BOSS 血量降到零后进入已击败态，不再接受命中。

排名按伤害从高到低排列，伤害相同时按加入顺序先后排列，名次从 1 开始。结算只能发生在已击败的 BOSS 上，同一名参与者只能领取一次奖励；批量结算按内部游标在名次顺序上分批推进，每轮只处理预算内的参与者，已结算的参与者原样保留。配置变更会推进账本代际，合法快照恢复到新实例后，BOSS、伤害、名次、结算与计数都能继续推进。

## 两个目标

目标一：同一名玩家在同一只 BOSS 上只能结算一次，伤害相同的玩家按加入顺序稳定排名；伤害计入、击败、结算与校验之后，总伤害、剩余血量、参与者人数、已结算人数与奖励总量必须对得上；空标识、重复 BOSS、零或负血量、零或负奖励、零或负伤害、超过单次伤害上限、未知 BOSS、已击败 BOSS 与超过伤害上限的累计伤害必须被拒绝且不改变现有记录。

目标二：参与记录达到十万时，单次伤害计入、单次排名查询与单轮结算的 p99 不高于五毫秒，常驻内存不高于一百二十八兆，单次名次查询的候选比较不超过八次；每轮结算最多翻看三十二条参与记录，记录继续增加也不得抬高单次开销。两个目标互相制约，不得为达成一个牺牲另一个。

## 对外方法

构造函数返回可用对象。`Config`、`Generation`、`Boss`、`Bosses`、`BossCount`、`Damage`、`Ranking`、`Rank`、`ParticipantCount`、`Award`、`Settled`、`RewardsTotal`、`DamageCapLeft`、`TotalDamage`、`Stats` 只读当前状态；`Configure`、`RegisterBoss`、`Hit`、`SettlePlayer`、`Settle`、`Snapshot`、`Restore` 在桩状态下返回未实现错误。

## 运行方式

```bash
cd "/mnt/d/CC-领域专项/工作区/batch67-go-3p/batch67-go-game-world-boss-damage-ledger"
export GOCACHE=/home/admin/.cache/go-build-2p
gofmt -w .
go build ./...
go vet ./...
go test ./... -count=1 -v
```

桩状态下 15 条用例全部失败（15 FAIL / 0 PASS / 0 SKIP），实现完成后应全部通过。
