# batch67-go-infra-retained-message-window

- 模块路径：`gsb/batch67-go-infra-retained-message-window`
- 包名：`task`
- 实现文件：`retained_message_window.go`
- 核心类型：`RetainedBroker`
- 用例目录：`tests/`

## 题面

同一主题被新的保留内容覆盖之后，新订阅者仍然先收到更早的那一份，覆盖次数越多，旧内容被回放的次数越多。快照之后又推进了保留窗口，用更早的快照恢复仍然成功，窗口和保留内容一起退回旧状态，已经覆盖掉的消息重新出现。枚举主题与待清理顺序时，同一批主题在不同轮次以不同次序出现，逐条跟进的一方反复看到假变化。五万条保留消息并存时，一次投递从不足一毫秒涨到几十毫秒，常驻内存翻倍，单轮清理处理的条数随总量上涨。

目标：让每个主题的最新保留内容、保留索引与订阅投递始终共用同一份事实，任何时刻都能互相核对。目标一：每次覆盖后只能投递最新保留内容，已覆盖的旧内容不得再投给新订阅者；快照之后保留窗口或保留内容推进时，恢复更早的快照必须整份拒绝；主题枚举、投递顺序与清理顺序必须稳定且可重复；空标识、重复订阅、未知订阅、超出主题与订阅者容量、超出保留字节与把保留窗口往回调一律拒绝且不改变内容、版本与计数；覆盖、投递、过期清理、恢复与查询之后，主题数、保留条数、字节数与订阅数必须逐项对得上。目标二：五万条保留消息并存时，一次投递的 p99 压在五毫秒以内，常驻内存压在六十四兆以内，单轮清理处理的条数不超过三十二条；每轮最多处理配置给定的条数，消息再多也不得抬高一次投递的开销。两边指标一起守住，单边好看不算数。

## 机制

保留消息代理把主题表、保留索引、订阅表、保留代际、修订号与操作计数放在同一份状态和同一个临界区里。每个主题只保留一条最新内容，覆盖写推进版本并记录被替换的字节数；新订阅者按订阅主题取当前保留内容，没有保留内容的主题按缺失计数。保留代际只由窗口推进，内容是否到期按代际差与窗口代数判定；清理按到期先后有界处理。整个实例可整体导出与恢复，恢复只接受不早于当前修订的快照，导出内容对调用方不透明。

## 对外方法

构造函数返回可用对象。`Config`、`Generation`、`Revision`、`TopicCount`、`RetainedCount`、`SubscriberCount`、`RetainedBytes`、`Stats`、`Topics`、`RetainedList`、`Retained`、`Subscriber`、`Subscribers`、`Subscription` 只读当前状态；`Configure`、`Retain`、`Subscribe`、`Unsubscribe`、`Deliver`、`Purge`、`Advance`、`Expire`、`Audit`、`Snapshot`、`Restore` 在桩状态下返回未实现错误。

## 运行方式

```bash
cd "/mnt/d/CC-领域专项/工作区/batch67-go-4p/batch67-go-infra-retained-message-window"
export GOCACHE=/home/admin/.cache/verify-rmw
gofmt -w .
go build ./...
go vet ./...
go test ./... -count=1 -v
```

桩状态下 15 条用例全部失败（15 FAIL / 0 PASS / 0 SKIP），实现完成后应全部通过。
