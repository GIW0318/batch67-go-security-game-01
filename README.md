# batch67-go-security-saml-assertion-replay-cache

- 模块路径：`gsb/batch67-go-security-saml-assertion-replay-cache`
- 包名：`task`
- 实现文件：`saml_assertion_replay_cache.go`
- 核心类型：`SAMLAssertionReplayCache`
- 用例目录：`tests/`

## 机制

断言表与重放缓存共用同一份代际、同一份签发方预算和同一个清理游标。断言按注册顺序编号，登记签发方、主体、受众、状态、登记代际与到期代际；签发方名下未兑换的断言受预算约束，过期与作废会把断言推向终态并释放预算。兑换要求断言仍在待兑换状态且未越过到期代际，状态判定、状态迁移、兑换记录与重放缓存条目必须在同一临界区内完成；兑换成功后重放缓存按断言标识保留一条记录，保留窗内该标识既不能再被兑换，也不能被重新登记。

重放缓存与断言表分别按保留窗回收：断言记录在到期代际加保留窗之后可回收，重放条目在写入代际加保留窗之后可回收。清理按预算逐轮推进并从中断处继续，仍然有效的记录保持不变。配置变更推进代际且不驱逐已有记录。

快照是不透明字节，恢复后断言、兑换记录、重放缓存、签发方预算、代际与计数必须能继续推进；损坏、截断或空载荷整次拒绝且不改变现有缓存。

## 两个目标

目标一：同一份断言的并发兑换只允许成功一次，重复兑换、过期兑换与已作废兑换必须被拒绝且不产生第二条兑换记录；空标识、重复断言、未知断言、签发方预算超限与重放窗内重复登记全部被拒绝且不改变现有缓存；快照恢复后的可见状态与兑换进度一致。

目标二：断言记录达到十万条（其中八万条已兑换）时，单次兑换判定的 p99 不高于两毫秒，每轮过期清理的 p99 不高于五毫秒，常驻内存不高于一百二十八兆，单次判定的候选比较不超过八次；每轮清理最多翻看六十四条记录，记录继续增加也不得抬高单次开销；两个目标互相制约，不得为达成一个牺牲另一个。

## 对外方法

构造函数返回可用对象。`Config`、`Generation`、`Assertion`、`Assertions`、`AssertionCount`、`Consumption`、`Consumptions`、`Replay`、`IsReplayed`、`ReplayCount`、`Verify`、`IssuerUsage`、`LastSweep`、`Stats` 只读当前状态；`Configure`、`RotateGeneration`、`RegisterAssertion`、`Exchange`、`ExpireAssertion`、`RevokeAssertion`、`SetIssuerLimit`、`Sweep`、`Snapshot`、`Restore` 在桩状态下返回未实现错误。

## 运行方式

```bash
cd "/mnt/d/CC-领域专项/工作区/batch67-go-3p/batch67-go-security-saml-assertion-replay-cache"
export GOCACHE=/home/admin/.cache/go-build-2p
gofmt -w .
go build ./...
go vet ./...
go test ./... -count=1 -v
```

桩状态下 15 条用例全部失败（15 FAIL / 0 PASS / 0 SKIP），实现完成后应全部通过。
