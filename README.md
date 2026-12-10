# batch67-go-security-oauth-token-introspection-cache

- 模块路径：`gsb/batch67-go-security-oauth-token-introspection-cache`
- 包名：`task`
- 实现文件：`oauth_token_introspection_cache.go`
- 核心类型：`TokenIntrospectionCache`
- 用例目录：`tests/`

## 机制

令牌自省缓存把客户端配额、令牌自省结果、令牌状态、客户端的令牌索引与清理游标放在同一份令牌记录、同一份代际和同一份序号里。每个客户端登记时带令牌配额，令牌第一次自省时写入活跃记录并取得缓存时间、到期时间与缓存顺序，之后的自省命中同一条记录并累加命中次数；同一令牌只能归属一个客户端，换客户端自省会按归属不符拒绝。客户端同时维护缓存令牌数与活跃令牌数，撤销只把令牌转为撤销态，不立刻释放缓存名额。

到期按缓存时钟惰性推进：自省到过期令牌时把它转为过期态，清理按预算在缓存顺序上分批推进，移除过期与撤销记录并释放客户端的缓存名额。配置变更与时钟前进都会推进缓存代际，合法快照恢复到新实例后，客户端配额、令牌状态、命中次数、清理游标、代际与计数都能继续推进。

## 两个目标

目标一：同一枚令牌在并发自省下只能填入一次缓存，其余调用都必须看到缓存命中；已撤销与已过期的令牌不能继续自省，同一枚令牌只能归属一个客户端；自省、撤销、清理与恢复之后，客户端缓存令牌数、活跃令牌数、命中次数与配额必须对得上；空标识、重复客户端、零或负配额、越界范围、未知客户端、未知令牌、重复撤销与回退时钟必须被拒绝且不改变现有记录。

目标二：令牌记录达到十万时，单次自省、单次客户端索引查询与单轮清理的 p99 不高于两毫秒，常驻内存不高于一百二十八兆，单次自省与客户端索引查询的候选比较不超过八次；每轮清理最多翻看三十二条令牌记录，记录继续增加也不得抬高单次开销。两个目标互相制约，不得为达成一个牺牲另一个。

## 对外方法

构造函数返回可用对象。`Config`、`Generation`、`Now`、`Client`、`Clients`、`ClientCount`、`Token`、`ClientTokens`、`TokenCount`、`ActiveCount`、`LastSweep`、`Stats` 只读当前状态；`Configure`、`AdvanceTo`、`RegisterClient`、`SetClientLimit`、`Introspect`、`Revoke`、`RevokeClient`、`Sweep`、`Snapshot`、`Restore` 在桩状态下返回未实现错误。

## 运行方式

```bash
cd "/mnt/d/CC-领域专项/工作区/batch67-go-3p/batch67-go-security-oauth-token-introspection-cache"
export GOCACHE=/home/admin/.cache/go-build-2p
gofmt -w .
go build ./...
go vet ./...
go test ./... -count=1 -v
```

桩状态下 15 条用例全部失败（15 FAIL / 0 PASS / 0 SKIP），实现完成后应全部通过。
