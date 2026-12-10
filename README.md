# batch67-go-game-battle-pass-purchase-ledger

- 模块路径：`gsb/batch67-go-game-battle-pass-purchase-ledger`
- 包名：`task`
- 实现文件：`battle_pass_purchase_ledger.go`
- 核心类型：`BattlePassPurchaseLedger`
- 用例目录：`tests/`

## 机制

战令购买账本把订单、支付、发货、退款与玩家和活动两级订单索引放在同一份订单表、同一份代际和同一份校验预算里。订单按购买顺序登记为待支付，支付金额必须与订单价格一致；只有已支付的订单才能发货，发货按订单数量写入发货记录并把订单置为已发货；只有已支付且未发货的订单才能退款，退款金额等于订单价格。同一订单只能发货一次、只能退款一次，订单状态、玩家订单数、活动订单数与发货单位数必须始终互相对得上。

玩家索引按玩家保存订单与发货顺序，活动索引按活动保存订单顺序和已支付、已发货、已退款与单位小计；订单查询、玩家订单查询与活动订单查询都经由这两级索引定位，不逐条翻看整张订单表。代际推进后，已有索引条目标记为旧的构建代际，校验按预算逐轮翻看玩家索引条目并重新对齐计数，每轮最多翻看上限内的条目，游标从哪里停下就从哪里继续。合法快照带版本、边界、代际、序号、订单、发货、退款与计数，恢复到新实例后订单、索引、代际与计数都能继续推进。

## 两个目标

目标一：同一订单只能发货一次、同一订单只能退款一次，同一订单只能登记一次；购买、支付、发货、退款与校验之后订单状态、玩家订单数、活动订单数与发货单位数必须对得上；空标识、重复订单、超量、超价、超限、未支付就发货、已发货再退款、未知订单与非法配置必须被拒绝且不改变现有记录。

目标二：订单与发货记录达到十万时，单笔购买、单笔发货、单笔订单查询、单次玩家订单查询与单轮校验的 p99 不高于五毫秒，常驻内存不高于一百二十八兆，单笔发货与玩家订单查询的候选比较不超过八次；每轮校验最多翻看三十二条玩家索引条目，订单再多也不得抬高单轮开销。两个目标互相制约，不得为达成一个牺牲另一个。

## 对外方法

构造函数返回可用对象。`Config`、`Generation`、`Order`、`Orders`、`OrderCount`、`PlayerOrders`、`PlayerOrderCount`、`SeasonSummary`、`SeasonOrders`、`StatusCount`、`GrantRecord`、`PlayerGrants`、`GrantCount`、`LastAudit`、`Stats` 只读当前状态；`Configure`、`RotateGeneration`、`Purchase`、`Pay`、`Grant`、`Refund`、`Audit`、`Snapshot`、`Restore` 在桩状态下返回未实现错误或零值。

## 运行方式

```bash
cd "/mnt/d/CC-领域专项/工作区/batch67-go-3p/batch67-go-game-battle-pass-purchase-ledger"
export GOCACHE=/home/admin/.cache/go-build-2p
gofmt -w .
go build ./...
go vet ./...
go test ./... -count=1 -v
```

桩状态下 15 条用例全部失败（15 FAIL / 0 PASS / 0 SKIP），实现完成后应全部通过。
