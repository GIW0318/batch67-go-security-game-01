# batch67-go-game-inventory-enchant-ledger

- 模块路径：`gsb/batch67-go-game-inventory-enchant-ledger`
- 包名：`task`
- 实现文件：`inventory_enchant_ledger.go`
- 核心类型：`InventoryEnchantLedger`
- 用例目录：`tests/`

## 机制

附魔账本把材料定义、逐玩家材料余额、装备登记、附魔与回退、属性索引放在同一份状态、同一份修订号和同一个代际里。材料定义登记属性名、每次附魔增加的属性值与消耗数量；材料按玩家与材料分别记余额；装备按登记顺序编号，保存等级、归属玩家、基础属性与已应用附魔。附魔校验装备、材料、余额、等级上限与属性数量上限后，一次扣减材料余额、增加等级、合并同名属性并更新属性索引，同时推进全局修订号与装备修订号。回退只撤销最近一次附魔，按应用顺序减回属性值并降低等级，不退还材料。拆解把装备从玩家与属性索引中移除并留下墓碑，压缩清理墓碑与零余额，保留仍有余额的材料与存活装备。按属性查询、按属性计数、玩家装备列表与材料持有列表共用同一张属性索引与同一份余额表。整个实例可整体保存与恢复，快照对调用方不透明。

## 两个目标

目标一：同一件装备的一次附魔只能扣一次材料、只能成功一次，同一份属性只能增加一次；材料不足、重复附魔、超出等级、超出属性数量、未知材料与未知装备必须被拒绝且不改变现有材料与属性；附魔、回退、拆解、压缩与查询之后，剩余装备的先后顺序、属性数值与材料余额必须对得上。

目标二：五万件装备记录并存时，单次附魔与单次属性查询的 p99 不高于五毫秒，常驻内存不高于六十四兆，单次查询检查的条目不超过三十二条；每轮压缩最多处理配置给定的条目，记录继续增加也不得抬高单次开销。两个目标互相制约，不得为达成一个牺牲另一个。

## 对外方法

构造函数返回可用对象。`Config`、`Generation`、`Stats`、`Material`、`Materials`、`MaterialBalance`、`PlayerMaterials`、`Item`、`PlayerItems`、`ItemCount`、`Attributes`、`ItemsByAttribute`、`AttributeCount` 只读当前状态；`Configure`、`DefineMaterial`、`GrantMaterial`、`RegisterItem`、`Enchant`、`RemoveEnchant`、`Dismantle`、`Compact`、`Snapshot`、`Restore` 在桩状态下返回未实现错误。

## 运行方式

```bash
cd "/mnt/d/CC-领域专项/工作区/batch67-go-3p/batch67-go-game-inventory-enchant-ledger"
export GOCACHE=/home/admin/.cache/go-build-2p
gofmt -w .
go build ./...
go vet ./...
go test ./... -count=1 -v
```

桩状态下 15 条用例全部失败（15 FAIL / 0 PASS / 0 SKIP），实现完成后应全部通过。
