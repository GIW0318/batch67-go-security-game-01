# batch67-go-infra-binding-cache-rebind

- 模块路径：`gsb/batch67-go-infra-binding-cache-rebind`
- 包名：`task`
- 实现文件：`binding_cache_rebind.go`
- 核心类型：`TopicBindingRouter`
- 用例目录：`tests/`

## 题面

解绑之后旧的那条绑定还在生效：同一个主题键仍然被投到原来的队列，命中数继续增长；把同一个主题重新绑到另一个队列之后，投递又回到老队列，两个队列同时收到同一条消息。调用方拿到绑定清单后改了一项再查，路由跟着清单一起变了，绑定表本身却没有任何变更记录。准备重绑之后，队列先被解绑，随后确认重绑仍然成功，队列挂上一条谁也查不到的绑定，绑定计数与队列视图对不上。五万条绑定并存时，一次路由与一次绑定清单查询从不足一毫秒涨到几十毫秒，常驻内存翻倍，单轮匹配比较的条数随总量上涨。

目标：让绑定表、匹配缓存与重绑确认始终共用同一份事实，并能互相核对。目标一：解绑之后旧绑定不得再命中，重绑必须按新的绑定表路由，缓存不得返回解绑或重绑之前的结论；重绑检查之后队列被解绑或再次重绑的，确认必须重判并拒绝；调用方改写取回的绑定清单不得改变绑定表与后续路由，绑定清单必须与绑定表逐项一致。目标二：五万条绑定并存时，一次路由与一次绑定清单查询的 p99 不高于五毫秒，常驻内存不高于六十四兆，单轮匹配比较的条数不超过三十二条；每轮清理最多处理配置给定的缓存条目，绑定继续增加也不得抬高单次开销。两套阈值互为前提，不能拿一边的让步换另一边。。

## 机制

主题绑定路由把绑定表、逐队列版本、待确认重绑与匹配缓存放在同一份状态里。绑定给队列分配逐队列版本并抬高表版本；解绑与重绑同样抬高表版本。路由先看缓存，缓存项带上它计算时的表版本，只有版本仍与当前表一致才复用，否则按当前绑定表重新计算；返回的队列列表是副本。重绑在准备时记录队列、目标模式、逐队列版本与表版本，确认时逐队列版本必须仍然一致，期间被解绑或再次重绑则整次拒绝。清理按预算回收表版本落后的缓存项。快照带绑定表、逐队列版本、表版本、准备表与计数，恢复按结构整体替换。

## 对外方法

构造函数返回可用对象。`Config`、`Generation`、`TableVersion`、`BindingCount`、`QueueCount`、`PatternCount`、`CacheSize`、`CachedKeys`、`PendingRebinds`、`Binding`、`Bindings`、`BindingVersion`、`QueuesFor`、`Stats`、`Audit` 只读当前状态；`Configure`、`Bind`、`Unbind`、`BeginRebind`、`CommitRebind`、`AbortRebind`、`Route`、`Expire`、`Snapshot`、`Restore` 在桩状态下返回未实现错误。

## 运行方式

```bash
cd "/mnt/d/CC-领域专项/工作区/batch67-go-4p/batch67-go-infra-binding-cache-rebind"
export GOCACHE=/home/admin/.cache/go-build-4p
gofmt -w .
go build ./...
go vet ./...
go test ./... -count=1 -v
```

桩状态下 15 条用例全部失败（15 FAIL / 0 PASS / 0 SKIP），实现完成后应全部通过。
