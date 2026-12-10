# batch67-go-infra-subscriber-backpressure

- 模块路径：`gsb/batch67-go-infra-subscriber-backpressure`
- 包名：`task`
- 实现文件：`subscriber_backpressure.go`
- 核心类型：`SubscriberRegistry`
- 用例目录：`tests/`

## 题面

订阅端的积压上限从六十四收到十六以后，配置入口当场报错，上限停在原处，四名订阅者每人二十条的积压照旧被当成未超限；把上限收小并重新起实例之后，既有积压被裁掉一截，丢失的条数无处可查。某个订阅者已经被降级，确认投递仍然按降级前的检查落账，积压水位与订阅视图一边多一边少。清理慢消费者之后，报告说丢掉了一批消息，按订阅逐条查看积压却一条没少。五万条积压消息并存时，一次投递与一次积压查询从不足一毫秒涨到几十毫秒，常驻内存翻倍，单轮降级检查的订阅数随总量上涨。

目标：让积压水位、降级标记与投递确认始终共用同一份事实，并能互相核对。目标一：积压上限收缩必须被接受，收缩后的上限对既有积压与新投递按当前值重判，既有积压不得被裁掉；降级检查之后确认投递的，必须按当前订阅状态重判并拒绝；自产快照必须被恢复路径接受且既有积压、降级标记与上限不得丢失；清理慢消费者报告的消息数必须等于实际减少的积压，积压水位与订阅视图必须逐项对得上，订阅视图不得被调用方改写。目标二：五万条积压消息并存时，一次投递与一次积压查询的 p99 不高于五毫秒，常驻内存不高于六十四兆，单轮降级检查的订阅数不超过三十二个；每轮最多处理配置给定的消息数，订阅继续增加也不得抬高单次开销。两项要求互相卡住，只满足一边不能交付。。

## 机制

订阅背压把订阅表、逐订阅积压、降级标记、待确认投递与代际放在同一份状态里。投递只接受状态仍为正常的订阅者，追加后的积压不得超过当前上限；上限一旦收缩，既有积压原样保留，新投递按新上限判定。降级把订阅者标为慢消费者并保留其积压，之后的直接投递一律拒绝。两段式投递在准备时记录订阅者、消息数、订阅代次与代际，确认时按当前状态重判，期间被降级或积压越过上限则拒绝。清理慢消费者只处理已降级的订阅者，按预算把超出上限的积压裁掉，报告的消息数必须等于实际减少的积压。封存之后所有变更一律拒绝。快照带订阅表、积压、降级标记、待确认投递、上限与计数，恢复整份替换。

## 对外方法

构造函数返回可用对象。`Config`、`Generation`、`Sealed`、`SubscriberCount`、`ActiveCount`、`DegradedCount`、`PendingDelivers`、`TotalBacklog`、`BacklogLimit`、`Subscription`、`Subscriptions`、`Backlog`、`BacklogView`、`Stats`、`Audit` 只读当前状态；`Configure`、`Subscribe`、`Unsubscribe`、`Deliver`、`BeginDeliver`、`CommitDeliver`、`AbortDeliver`、`Degrade`、`EvictSlow`、`Seal`、`Snapshot`、`Restore` 在桩状态下返回未实现错误。

## 运行方式

```bash
cd "/mnt/d/CC-领域专项/工作区/batch67-go-4p/batch67-go-infra-subscriber-backpressure"
export GOCACHE=/home/admin/.cache/go-build-4p
gofmt -w .
go build ./...
go vet ./...
go test ./... -count=1 -v
```

桩状态下 15 条用例全部失败（15 FAIL / 0 PASS / 0 SKIP），实现完成后应全部通过。
