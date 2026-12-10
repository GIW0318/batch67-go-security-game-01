# batch67-go-game-inventory-set-bonus-index

本包为 2 分题 A 包，按 15 条测试模板组织。

- 模块路径：`gsb/batch67-go-game-inventory-set-bonus-index`
- 包名：`task`
- 实现文件：`inventory_set_bonus_index.go`
- 核心类型：`InventorySetBonusIndex`
- 用例目录：`tests/`

## 机制

套装加成与部位索引共用一个实例。套装登记若干递增的件数档位与对应攻防加成，物品登记所属套装与装备部位。每位玩家按部位保存一件穿戴中的物品，穿上新物品会替换同部位旧物品并同步件数；脱下释放部位。件数按当前穿戴实时统计。激活把该套装最高档位要求的全部加成锁定到玩家身上并记录周期与修订号，同一玩家同一套装只能激活一次；取消激活只移除加成，不改变穿戴。过期动作按预算把早于给定周期的激活移除，清理动作回收既无穿戴也无激活的玩家账。穿戴、替换、脱下、激活、取消、过期与清理共用同一份修订号、周期、代际与预算，整个实例可整体保存与恢复，快照对调用方不透明。

## 可观测行为

- 同一名玩家同时激活同一套套装效果，两边的加成都记进了属性。
- 换上一件新部位的装备后，旧部位的套装件数还在，件数对不上。
- 同一件装备被两名玩家同时穿上后，部位占用数比人数还多。
- 装备与激活记录攒到几万条后，单次穿戴、单次激活和每轮清理都明显变慢，进程内存一路上涨。
- 已经过期的套装激活一直留在属性里，新的套装效果反而激不活。

## 两个目标

- 目标一：同一名玩家对同一套套装只能激活一次；件数必须按当前穿戴实时变化，穿脱、替换、激活与清理之后部位占用、件数与加成必须对得上；空标识、未知套装、未知部位、件数不够、重复激活与容量超限必须被拒绝且不改变现有穿戴与加成。
- 目标二：五万条装备记录并存时，单次穿戴与单次激活的 p99 耗时不高于五毫秒、常驻内存不高于六十四兆、单轮清理与件数统计比较的记录不超过三十二条；记录再多也不得抬高单次开销。

两个目标互相制约，不得为达成一个牺牲另一个。

## 对外方法

构造函数返回可用对象。`Config`、`Generation`、`Cycle`、`Stats`、`Set`、`Sets`、`Item`、`Items`、`ItemsInSet`、`ItemSlots`、`Worn`、`WornInSlot`、`PieceCount`、`Activation`、`PlayerActivations`、`PlayerBonus`、`SetActivationCount`、`SlotOccupancy`、`SlotSummary` 只读当前状态；`Configure`、`AdvanceCycle`、`DefineSet`、`DefineItem`、`Equip`、`Unequip`、`Activate`、`Deactivate`、`Purge`、`Compact`、`Snapshot`、`Restore` 在桩状态下返回未实现错误。

## 运行

```bash
cd "/mnt/d/CC-领域专项/工作区/batch67-go-3p/batch67-go-game-inventory-set-bonus-index"
export GOCACHE=/home/admin/.cache/go-build-2p
export GOFLAGS=-mod=mod
gofmt -w .
go build ./...
go vet ./...
go test ./... -count=1 -v
```

桩状态下 15 条用例全部失败（15 FAIL / 0 PASS / 0 SKIP），实现完成后应全部通过。
