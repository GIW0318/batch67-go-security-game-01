# batch67-go-security-saml-metadata-cache

- 模块路径：`gsb/batch67-go-security-saml-metadata-cache`
- 包名：`task`
- 实现文件：`saml_metadata_cache.go`
- 核心类型：`SAMLMetadataCache`
- 用例目录：`tests/`

## 机制

SAML 元数据缓存把实体元数据、角色索引、版本、到期时间、刷新游标与清理游标放在同一份实体记录、同一份代际和同一份序号里。每份元数据记录实体标识、角色、属性数、版本、刷新时刻、到期时刻与登记顺序；发布时写入版本一，并按角色挂到实体索引上，同一角色有自己的容量。时钟到达到期时刻后元数据进入待刷新状态，刷新会推进版本、重置刷新时刻与到期时刻；清理按预算在登记顺序上分批移除已经到期的记录，并释放实体与角色的名额。

刷新巡查也按预算逐轮推进，每轮只翻看待刷新上限内的实体，未到期的实体原样保留。配置变更与时钟前进都会推进缓存代际，合法快照恢复到新实例后，实体版本、角色索引、到期时间、巡查游标、代际与计数都能继续推进。

## 两个目标

目标一：同一份元数据在并发刷新下只能推进一次版本，同一份元数据只能登记一次；发布、刷新、巡查、清理与恢复之后，实体版本、刷新时刻、到期时刻、角色计数与属性总量必须对得上；空标识、空角色、负属性数、超过属性上限、重复实体、零容量、未知实体、未到期刷新与回退时钟必须被拒绝且不改变现有记录。

目标二：实体元数据达到五万时，单次发布、单次刷新、单次实体索引查询与单轮刷新巡查的 p99 不高于两毫秒，常驻内存不高于六十四兆，单次发布与实体索引查询的候选比较不超过八次；每轮刷新巡查与每轮清理最多翻看三十二条实体记录，记录继续增加也不得抬高单次开销。两个目标互相制约，不得为达成一个牺牲另一个。

## 对外方法

构造函数返回可用对象。`Config`、`Generation`、`Now`、`Metadata`、`EntityIndex`、`EntityCount`、`TotalEntities`、`Due`、`LastRefresh`、`LastPurge`、`Roles`、`Stats` 只读当前状态；`Configure`、`AdvanceTo`、`Publish`、`Refresh`、`RefreshDue`、`Drop`、`Purge`、`Snapshot`、`Restore` 在桩状态下返回未实现错误。

## 运行方式

```bash
cd "/mnt/d/CC-领域专项/工作区/batch67-go-3p/batch67-go-security-saml-metadata-cache"
export GOCACHE=/home/admin/.cache/go-build-2p
gofmt -w .
go build ./...
go vet ./...
go test ./... -count=1 -v
```

桩状态下 15 条用例全部失败（15 FAIL / 0 PASS / 0 SKIP），实现完成后应全部通过。
