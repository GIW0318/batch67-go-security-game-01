# batch67-go-game-auction-house-ledger

- 模块路径：`gsb/batch67-go-game-auction-house-ledger`
- 包名：`task`
- 实现文件：`auction_house_ledger.go`
- 核心类型：`AuctionHouseLedger`
- 用例目录：`tests/`

## 机制

拍卖账本把拍品、出价与结算流水放在同一份记录、同一份代际和同一组预算里。拍品按上架顺序编号，登记卖家、物品、起拍价、状态、出价笔数、当前最高价与关拍轮次；拍品在关拍轮次之前保持开放。出价按全局顺序编号，第一笔必须达到起拍价，之后的每一笔必须比当前有效最高价高出配置的最小加价幅度；同一名出价者在一件拍品上只能持有一笔有效出价，被超价之后可以再次出价。撤回有效出价时，上一笔仍可用的出价会重新成为最高价。

结算只能发生在开放且有出价的拍品上，一次结算写入一条流水并同时给卖家记入、给买家记出，流水只增不改；没有出价的拍品只能流拍，流拍时所有出价转为失效且不写流水。关拍按预算逐轮推进，每轮只翻看上限内的拍品并从中断处继续，有出价的拍品走结算，没有出价的拍品走流拍。整理只移除已结算或已流拍的拍品及其出价记录，结算流水、余额、开放拍品与有效出价必须原样保留。配置变更会推进账本代际，合法快照恢复到新实例后，拍品、出价、流水、余额、代际与计数都能继续推进。

## 两个目标

目标一：同一件拍品只能结算一次，同一笔出价只能处于一个有效状态；撤回、关拍与整理之后，剩余出价的先后顺序、最高出价与余额必须对得上；空标识、未知拍品、重复拍品、低于起拍价或加价幅度的出价、重复出价、重复结算与回退轮次必须被拒绝且不改变现有账本。

目标二：出价记录达到五万条时，单次出价、单次结算与每轮关拍的 p99 不高于五毫秒，常驻内存不高于六十四兆，单次查询的候选比较不超过八次；每轮关拍最多翻看三十二条记录，记录继续增加也不得抬高单次开销。两个目标互相制约，不得为达成一个牺牲另一个。

## 对外方法

构造函数返回可用对象。`Config`、`Cycle`、`Generation`、`Lot`、`Lots`、`HighestBid`、`BidderBid`、`BidCount`、`BidRecord`、`Settlement`、`Settlements`、`Balance`、`Pending`、`Stats` 只读当前状态；`Configure`、`AdvanceTo`、`OpenLot`、`Bid`、`WithdrawBid`、`Settle`、`VoidLot`、`Reclaim`、`Compact`、`Snapshot`、`Restore` 在桩状态下返回未实现错误。

## 运行方式

```bash
cd "/mnt/d/CC-领域专项/工作区/batch67-go-3p/batch67-go-game-auction-house-ledger"
export GOCACHE=/home/admin/.cache/go-build-2p
gofmt -w .
go build ./...
go vet ./...
go test ./... -count=1 -v
```

桩状态下 15 条用例全部失败（15 FAIL / 0 PASS / 0 SKIP），实现完成后应全部通过。
