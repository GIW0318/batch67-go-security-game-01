# batch67-go-game-battle-pass-tier-ledger

- 模块路径：`gsb/batch67-go-game-battle-pass-tier-ledger`
- 包名：`task`
- 实现文件：`battle_pass_tier_ledger.go`
- 核心类型：`BattlePassTierLedger`
- 用例目录：`tests/`

## 机制

战令等级账本把等级定义、奖励轨道、玩家经验与领取记录放在同一份等级表、同一份代际和同一份序号里。等级按从 1 开始的连续位置登记，所需经验必须随等级严格增加，每一档带奖励单位与版本；玩家登记时按已有经验落在轨道上的某一级，后续获得经验会沿轨道升等。同一名玩家对同一档奖励只能领取一次，领取时把该档当前的奖励单位写进领取记录，之后修订奖励不会改动已经发放的领取记录。

校验按预算逐轮推进，每轮只翻看上限内的玩家记录，把可见的已领等级数与奖励总量和领取记录重新对齐；晋升到更高等级不会重算已经领取的档位。配置变更会推进账本代际，合法快照恢复到新实例后，等级、玩家经验、领取记录、校验游标、代际与计数都能继续推进。

## 两个目标

目标一：同一名玩家在同一个等级上只能领到一次奖励，同一名玩家只能登记一次；升等、领取、修订奖励与校验之后，已领等级数、奖励总量、轨道顺序与玩家等级必须对得上；空标识、重复等级、越界等级、重复登记、未到达的等级、已领取的等级与非法配置必须被拒绝且不改变现有记录。

目标二：等级与轨道条目达到十万时，单次升等、单次领取、单次轨道查询与单轮校验的 p99 不高于五毫秒，常驻内存不高于一百二十八兆，单次升等与轨道查询的候选比较不超过八次；每轮校验最多翻看三十二条玩家记录，记录继续增加也不得抬高单次开销。两个目标互相制约，不得为达成一个牺牲另一个。

## 对外方法

构造函数返回可用对象。`Config`、`Generation`、`Tier`、`Tiers`、`TierCount`、`Track`、`TrackFrom`、`Player`、`PlayerCount`、`Claim`、`PlayerClaims`、`ClaimedCount`、`RewardTotal`、`Stats` 只读当前状态；`Configure`、`RegisterTier`、`ReviseTier`、`Enroll`、`GrantXP`、`ClaimReward`、`Audit`、`Snapshot`、`Restore` 在桩状态下返回未实现错误。

## 运行方式

```bash
cd "/mnt/d/CC-领域专项/工作区/batch67-go-3p/batch67-go-game-battle-pass-tier-ledger"
export GOCACHE=/home/admin/.cache/go-build-2p
gofmt -w .
go build ./...
go vet ./...
go test ./... -count=1 -v
```

桩状态下 15 条用例全部失败（15 FAIL / 0 PASS / 0 SKIP），实现完成后应全部通过。
