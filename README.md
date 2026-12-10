# batch67-go-security-policy-compile-cache-quota

- 模块路径：`gsb/batch67-go-security-policy-compile-cache-quota`
- 包名：`task`
- 实现文件：`policy_compile_cache_quota.go`
- 核心类型：`PolicyCompileCache`
- 用例目录：`tests/`

## 题面

策略包编译缓存的上限从六十四收到二十四之后，配置入口把新上限退回来，要求先清掉多出来的编译条目。按收缩后的上限导出的状态副本，用系统自身的恢复入口接收时被判定不可用，接收后四十八条编译条目与命中索引只剩下不到一半。同一条规则改到新版本之后，按该规则查缓存仍然返回旧版本的编译结果，命中计数还在旧条目上往上加。两个分片各编译了一条规则，查看其中一个分片的条目时，另一个分片的条目也出现在名单里，分片条目数与总数对不上。规则从几百条涨到五万条时，一次命中与一次分片查询从不足一毫秒涨到几十毫秒，常驻内存翻了一倍以上。

目标：让规则版本、编译条目、分片索引与命中计数始终共用同一份缓存事实，并能互相核对。目标一：缓存上限被收缩到现有条目数以下时，配置入口必须接受，存量条目与命中索引不得丢失，新增编译以新上限为限；自身产生的状态副本必须能被自身的恢复入口接受，恢复后规则表、编译条目、分片索引与命中计数逐项一致；规则版本前进后，旧版本的编译条目不得再被命中，必须按新版本重新编译；重复编译、版本不一致、未知规则、空标识、超出缓存总额、超出单分片名额、越界分片与未知票据一律拒绝，拒绝不改变条目、分片索引、修订号与代际；编译、命中、改版、分片查询与恢复之后，剩余条目的分片、版本、命中数与总数必须逐项对得上。目标二：五万条规则并存时，一次命中与一次分片查询的 p99 压在五毫秒以内，常驻内存压在六十四兆以内，单次命中比较的条目不超过三十二条；单次状态副本导出不得随条目数成倍放大，条目再多也不得抬高一次命中的开销。两组阈值同时生效，任何一组失守都按未达标处理。

## 机制

策略编译缓存把规则表、编译条目表、分片索引与命中计数放在同一份状态、同一个修订号和同一个代际里。编译按规则标识落到一个分片，同一条规则只能有一条编译条目；命中按规则标识取条目，同时核对条目版本与规则当前版本，版本不一致的条目视为缺失并计未命中；规则改版把旧编译条目与分片索引一并失效，之后必须按新版本重新编译；分片查询只返回本分片的条目并写回命中计数。整个缓存可整体导出与恢复，恢复按存储内容重建分片索引，收缩后的上限只约束后续编译。缓存还提供两段式编译：第一阶段只校验并记录观察到的代际，第二阶段复核后落地，撤销不落地。

## 对外方法

构造函数返回可用对象。`Config`、`Generation`、`Revision`、`Stats`、`EntryCount`、`RuleCount`、`ShardCount`、`PendingTickets`、`StaleEntries`、`ResidentBytes`、`Entry`、`Entries`、`EntriesInShard`、`Shards`、`Rule`、`Rules`、`Ticket` 只读当前状态；`Configure`、`Compile`、`CompileInto`、`CompileBundle`、`BeginCompile`、`CommitCompile`、`AbortCompile`、`Lookup`、`LookupAt`、`EditRule`、`ShardView`、`Audit`、`Snapshot`、`Restore` 在桩状态下返回未实现错误。

## 运行方式

```bash
cd "/mnt/d/CC-领域专项/工作区/batch67-go-4p/batch67-go-security-policy-compile-cache-quota"
export GOCACHE=/home/admin/.cache/verify-pcc
gofmt -w .
go build ./...
go vet ./...
go test ./... -count=1 -v
```

桩状态下 15 条用例全部失败（15 FAIL / 0 PASS / 0 SKIP），实现完成后应全部通过。
