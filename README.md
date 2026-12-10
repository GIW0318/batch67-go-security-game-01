# batch67-go-security-oauth-consent-ledger

- 模块路径：`gsb/batch67-go-security-oauth-consent-ledger`
- 包名：`task`
- 实现文件：`oauth_consent_ledger.go`
- 核心类型：`OAuthConsentLedger`
- 用例目录：`tests/`

## 机制

OAuth 授权同意账本把客户端定义、授权请求、同意记录与客户端、用户、范围三级索引放在同一份客户端表、同一份代际和同一份校验预算里。客户端按标识登记范围上限，修订只推进版本，不影响已经发出的请求与同意。授权请求按标识唯一，范围必须非空、不重复且不超过客户端的范围上限；请求可以在待处理状态下被同意或拒绝，同意后请求置为已同意并生成一条同意记录，拒绝后不生成同意记录。同一客户端与同一用户之间只能有一条生效同意，同一请求只能被同意一次；同意可以修订范围并推进版本，也可以撤销，撤销后不再占用用户的有效同意名额，也不再计入范围使用。

客户端索引按客户端保存请求顺序与同意顺序，用户索引按用户保存同意顺序，范围索引按范围保存生效同意数；客户端同意查询、用户同意查询与范围使用查询都经由这些索引定位，不逐条翻看整张同意表。代际推进后，已有客户端索引条目标记为旧的构建代际，校验按预算逐轮翻看客户端索引条目并重新对齐计数，每轮最多翻看上限内的条目，游标从哪里停下就从哪里继续。合法快照带版本、边界、代际、序号、客户端、请求、同意与计数，恢复到新实例后客户端、请求、同意、索引与计数都能继续推进。

## 两个目标

目标一：同一授权请求只能被同意一次，同一客户端与同一用户之间只能有一条生效同意，同一客户端只能登记一次；请求、同意、拒绝、撤销、修订与校验之后请求状态、客户端请求数、用户有效同意数、同意记录数与范围使用数必须对得上；空标识、空范围、重复范围、超范围上限、重复客户端、重复请求、未知请求、未知同意、已拒绝再同意、已同意再同意、已有生效同意、用户名额已满与非法配置必须被拒绝且不改变现有记录。

目标二：请求与同意记录达到十万时，单次请求、单次同意、单次同意查询、单次客户端同意查询与单轮校验的 p99 不高于两毫秒，常驻内存不高于一百二十八兆，单次同意与客户端同意查询的候选比较不超过八次；每轮校验最多翻看三十二条客户端索引条目，记录再多也不得抬高单轮开销。两个目标互相制约，不得为达成一个牺牲另一个。

## 对外方法

构造函数返回可用对象。`Config`、`Generation`、`Client`、`Clients`、`ClientCount`、`Request`、`Consent`、`Consents`、`ConsentCount`、`ConsentFor`、`ClientConsents`、`UserConsents`、`UserConsentCount`、`ActiveConsentCount`、`ClientSummary`、`ScopeUsage`、`LastAudit`、`Stats` 只读当前状态；`Configure`、`RotateGeneration`、`RegisterClient`、`ReviseClient`、`RequestConsent`、`Approve`、`Deny`、`Revoke`、`AmendConsent`、`Audit`、`Snapshot`、`Restore` 在桩状态下返回未实现错误或零值。

## 运行方式

```bash
cd "/mnt/d/CC-领域专项/工作区/batch67-go-3p/batch67-go-security-oauth-consent-ledger"
export GOCACHE=/home/admin/.cache/go-build-2p
gofmt -w .
go build ./...
go vet ./...
go test ./... -count=1 -v
```

桩状态下 15 条用例全部失败（15 FAIL / 0 PASS / 0 SKIP），实现完成后应全部通过。
