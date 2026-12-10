# batch67-go-game-auction-settlement-dispute

- 模块路径：`gsb/batch67-go-game-auction-settlement-dispute`
- 包名：`task`
- 实现文件：`auction_settlement_dispute.go`
- 核心类型：`AuctionDisputeLedger`
- 用例目录：`tests/`

## 机制

拍卖结算争议账本把拍卖结算、玩家余额、争议、仲裁、争议索引与仲裁索引放在同一份状态、同一份修订号和同一个代际里。每笔拍卖只能结算一次，结算时把金额从买家划给卖家；结算后买卖双方都能在配置的争议窗口内对这笔结算发起一次争议，争议按结算编号去重，状态依次经过开放、已分配、已裁决或已过期。争议开放时结算转为争议中，响应次数累加；分配仲裁员只对开放争议生效，并把争议转入仲裁员索引。裁决只对已分配争议生效且只能成功一次：支持退款时把结算金额从卖家划回买家并把结算转为已退款，驳回时把结算转为已放行且不动余额，两种情况都写入一条仲裁记录并进入仲裁员与结算两个仲裁索引。过期清理按预算逐轮处理已过窗口的争议，把争议转为已过期并放行结算，不动余额。压缩移除已裁决与已过期争议及其争议索引，保留结算、余额与全部仲裁记录。整个实例可整体保存与恢复，快照对调用方不透明。

## 两个目标

目标一：同一笔争议只能被裁决一次、只能退款一次，同一份结算只能被争议一次；重复裁决、重复争议、非当事人发起、超出争议窗口、未知结算与超出并发上限必须被拒绝且不改变现有余额与状态；裁决、过期、压缩与查询之后，剩余争议的先后顺序、状态、余额与人数必须对得上。

目标二：十万条争议记录并存时，单次裁决、单轮过期清理与单次索引查询的 p99 不高于五毫秒，常驻内存不高于一百二十八兆，单次查询检查的条目不超过三十二条；每轮清理最多处理配置给定的争议，记录继续增加也不得抬高单次开销。两个目标互相制约，不得为达成一个牺牲另一个。

## 对外方法

构造函数返回可用对象。`Config`、`Cycle`、`Generation`、`Stats`、`Pending`、`Settlement`、`Settlements`、`Balance`、`Dispute`、`DisputeForSettlement`、`Arbitration`、`ArbitrationsForSettlement`、`ArbitrationsByArbiter`、`DisputesByStatus`、`DisputesByArbiter` 只读当前状态；`Configure`、`AdvanceCycle`、`RecordSettlement`、`OpenDispute`、`Respond`、`AssignArbiter`、`Resolve`、`Sweep`、`Compact`、`Snapshot`、`Restore` 在桩状态下返回未实现错误。

## 运行方式

```bash
cd "/mnt/d/CC-领域专项/工作区/batch67-go-3p/batch67-go-game-auction-settlement-dispute"
export GOCACHE=/home/admin/.cache/go-build-2p
gofmt -w .
go build ./...
go vet ./...
go test ./... -count=1 -v
```

桩状态下 15 条用例全部失败（15 FAIL / 0 PASS / 0 SKIP），实现完成后应全部通过。
