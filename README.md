# batch67-go-game-auction-bid-escrow

本包为 2 分题 A 包，按 15 条测试模板组织。

- 模块路径：`gsb/batch67-go-game-auction-bid-escrow`
- 包名：`task`
- 实现文件：`auction_bid_escrow.go`
- 核心类型：`AuctionBidEscrow`
- 用例目录：`tests/`

## 机制

拍卖出价托管与冻结账共用一个实例。买家账户登记持有金额，可用余额等于持有金额减去冻结金额。拍品登记卖家、保留价与最小加价幅度；出价必须达到保留价并超过当前最高价一个加价幅度，接受时把金额冻结进该出价的托管记录并成为最高价，同时释放上一笔最高价的冻结。撤回只对当前最高价且进行中的出价成立，释放冻结并清空最高价。结算把最高价的冻结转为成交：赢家持有金额减少、卖家持有金额增加、写入一条不可改的结算记录；取消拍品释放最高价的冻结。过期动作按预算取消早于给定周期的开放拍品并释放冻结；清理动作移除已结算与已取消拍品及其出价、托管记录，结算记录、余额与开放拍品保留。资金、冻结、出价、托管、结算、周期、代际与预算共用同一份状态，整个实例可整体保存与恢复，快照对调用方不透明。

## 可观测行为

- 同一次出价被冻结了两遍，买家的可用余额少了一倍的出价金额。
- 同一件拍品结算后卖家收到了两笔相同的入账，买家也被扣了两次。
- 出价记录攒到几万条后，单次出价、单次结算和每轮过期都明显变慢，进程内存一路上涨。
- 已经结算和取消的拍品与落败出价一直留在账里，新的出价反而被挡住。
- 把冻结记录清理一遍之后，仍然有效的冻结金额对不上。

## 两个目标

- 目标一：同一次出价只能被冻结一次，同一件拍品只能结算一次；同一份冻结只能被释放或成交一次；低于保留价、加价幅度不足、余额不足、重复出价、重复结算、已关闭拍品与未知账户必须被拒绝且不改变现有资金与冻结；出价、撤回、结算、取消、过期与清理之后，可用余额、冻结总额、最高价与出价顺序必须对得上。
- 目标二：十万条出价记录并存时，单次出价与单次结算的 p99 耗时不高于五毫秒、常驻内存不高于一百二十八兆、单轮过期与冻结统计比较的记录不超过三十二条；记录再多也不得抬高单次开销。

两个目标互相制约，不得为达成一个牺牲另一个。

## 对外方法

构造函数返回可用对象。`Config`、`Generation`、`Cycle`、`Stats`、`Balance`、`Frozen`、`Deposited`、`FrozenTotal`、`Lot`、`Lots`、`OpenLots`、`BidRecord`、`BidsForLot`、`BidsForBidder`、`Escrow`、`SettlementFor` 只读当前状态；`Configure`、`AdvanceCycle`、`Deposit`、`OpenLot`、`Bid`、`Withdraw`、`Settle`、`CancelLot`、`Reconcile`、`Compact`、`Snapshot`、`Restore` 在桩状态下返回未实现错误。

## 运行

```bash
cd "/mnt/d/CC-领域专项/工作区/batch67-go-3p/batch67-go-game-auction-bid-escrow"
export GOCACHE=/home/admin/.cache/go-build-2p
export GOFLAGS=-mod=mod
gofmt -w .
go build ./...
go vet ./...
go test ./... -count=1 -v
```

桩状态下 15 条用例全部失败（15 FAIL / 0 PASS / 0 SKIP），实现完成后应全部通过。
