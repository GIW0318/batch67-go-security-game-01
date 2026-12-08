# 支付脚本完整性闸门 — 运行期复现与验收报告

模块：`gsb/batch67-go-safety-vuln-07`（包 `task`）
实现：`payment_script_integrity_gate.go`
验证资产：`verify/repro`（复现+验收矩阵）、`verify/load`（压测/采样/追踪）、`verify/acceptance`（边界与并发测试）、`verify/run_all.sh`（一键流水线）
证据产物：`artifacts/verification/`（JSON 报告、pprof、trace、完整日志）

## 结论

两个目标阈值在真实运行、采样与压测中同时满足，且 `go test -race ./...` 与 10 轮重复运行全绿：

| 验收项 | 阈值 | 实测 | 证据 |
| --- | --- | --- | --- |
| 摘要不符/算法不符/来源越界/清单外/只读页拒绝率 | 100%，放行 0 | 4550/4550 拒绝，0 放行（10 类×500 + 预算加载 50） | `artifacts/verification/repro-report.json` |
| 合法静态/动态脚本误拒 | 0 | 2688 次合法检查全部 allow，误拒 0 | 同上 `legit.false_rejects=0` |
| 每页脚本数上限 | ≤ 32 | 32 放行；33 加载返回 `ErrScriptBudget` 且不落页 | `verify/acceptance/acceptance_test.go` `TestAcceptanceHardCapsBoundary` |
| 单脚本摘要字节上限 | ≤ 65536 | 65536 放行；65537 判定 `digest_budget` | 同上；`load-report.json` |
| 整页校验耗时 | ≤ 50ms | 32×64KiB 最坏整页 max 0.876ms（压测采样）；基准 0.82ms/op | `artifacts/verification/load-report.json`；`go test -bench` |
| 并发稳定 | 无崩溃/死锁/泄漏 | 20s/64 worker 333.8 万操作 0 panic/0 异常；128 worker 10s 184 万操作同样为 0；goroutine 3→1 | `load-report.json`、`load-128w/load-report.json` |

## 缺陷复现（真实运行，非只读源码）

`verify/repro/main.go` 内置一个精确建模题述旧逻辑的朴素闸门 `naiveGate`，在同一进程里对拍真实闸门：

- 运行期插入继承初始清单信任：伪造插入 `ID=app`、`Host=cdn.evil.test`、携带与固定摘要一致的 `Digest` 和相同字节内容，朴素闸门 500/500 直接放行执行；把内容换成攻击载荷但复用旧摘要，同样 500/500 放行。
- 清单签名失败 fail-open：签名被改成 `forged-*` 后朴素闸门仍固定并放行该页脚本 500/500。
- 无硬性截断：朴素闸门一次接收 10000 个脚本与 10MiB 内容（约 7–8ms），无任何预算拒绝。

同一样本矩阵打到修复后的 `PaymentScriptIntegrityGate`：10 个攻击类别（`digest_mismatch`、`algorithm_not_allowed`、`host_not_allowed`、`outside_manifest_static/dynamic`、`dynamic_cross_origin_despite_digest`、`read_only_static/dynamic`、`digest_byte_budget`、`script_count_budget_load`）全部 100% 拒绝且原因码与契约一致；两个随机种子（`20261209`、`42`）结果完全一致。

## 根因与修复定位

- **运行期插入不再继承信任**：`CheckInsert`（`payment_script_integrity_gate.go:357`）与静态路径共用 `evaluate`（`payment_script_integrity_gate.go:531`）。动态插入必须先命中冻结清单（`:559`），再绑定声明算法/摘要与冻结项一致（`:573`），随后依次执行字节预算（`:566`）、算法白名单（`:592`）、来源白名单与冻结主机一致性（`:620`、`:625`）、重算摘要常量时比较（`:610`、`:615`），任一不过即 `block` 并写报告。
- **签名失败即隔离只读**：`LoadManifest` 验签失败时调用 `quarantinePage`（`payment_script_integrity_gate.go:288`、`:647`），页面以 `ReadOnly=true/Frozen=false/Verified=false` 发布并返回 `ErrBadSignature`；`evaluate` 对只读页返回 `ScriptCheck{Decision:block,Reason:read_only}` 与 `ErrReadOnlyPage`（`:551`），杜绝“跳过校验继续加载”。
- **硬性截断**：绝对上限常量 `HardMaxScriptsPerPage=32`、`HardMaxDigestBytes=65536`（`payment_script_integrity_gate.go:30`）；构造器把配置预算收敛到上限内（`:203`），加载时超过脚本数返回 `ErrScriptBudget`（`:296`），执行时内容字节超限直接 `digest_budget` 且不做哈希（`:566`）。题面单测的更紧预算（4 脚本/64 字节）仍按配置生效。
- **并发与边界**：单一 `sync.RWMutex` 保护页表、报告环与计数；`frozenPage` 发布后不可变，读路径返回深拷贝（`PinnedScripts`/`Reports`）；报告为 `MaxReports` 有界环，超额只增 `ReportsDropped`（`:673`）；`Snapshot`/`Restore` 为 JSON 信封，恢复前完整解析并复验签名、原子换表（`:459`）。空值、空主机/空签名/空快照、重复脚本 ID（`ErrInvalidManifest`）、32/33 与 65536/65537 边界、主机大小写/端口/根点/URL/userinfo/仿冒后缀、Load/Remove/Restore 时序交错，以及同页清单高频轮换（generation 递增）与 16 路热流量并发（`TestAcceptanceSamePageRotationUnderTraffic`，race 下通过）均有测试覆盖。

## 压测与追踪

- 20s、64 worker、17 页（每页 32 脚本，含 1 个 64KiB 脚本）混合流量：3,337,649 次操作，allow 2,103,234 / block 1,000,438，`unexpected_errors=0`、`panics=0`；期间 39 次快照恢复、10 次快照与业务流量交错。
- 最坏形状（单页 32 个脚本各 64KiB，共 2MiB）顺序校验 100 轮：p50 0.794ms、p99 0.873ms、max 0.876ms；基准 `BenchmarkFullPage32Scripts64KiB` 为 818,672 ns/op。
- 竞争下单次校验采样 524,288 个：p50 0.00067ms、p99 3.15ms、max 7.28ms；128 worker 时 p99 4.11ms、max 12.89ms，无错误。
- 追踪产物：`artifacts/verification/cpu.prof`、`mem.prof`、`mutex.prof`、`trace.out`（已用 `go tool trace` 验证可解析，HTTP 200）。pprof 显示 CPU 主要在 sha256/memmove/GC，互斥量等待来自 64–128 worker 对短临界区的竞争，无死锁特征；闸门自身不启动任何 goroutine。

## 复跑方式

```bash
# 本沙箱中默认 GOCACHE 只读，需指向 /tmp；普通环境可省略这两行
export GOCACHE=/tmp/gocache-uid74320 GOPATH=/tmp/gopath-uid74320

go test ./...                      # 题给 15 用例 + verify/acceptance 边界/并发用例
go test -race ./...                # 竞态检测
go test -count=10 ./...            # 反复运行
go test -bench=. -benchtime=1s ./verify/acceptance/
go run ./verify/repro              # 复现 + 阈值矩阵，写 artifacts/verification/repro-report.json
go run ./verify/load -duration=20s -workers=64
./verify/run_all.sh                # 上述全部步骤 + pprof 分析，日志在 artifacts/verification/full-run-*.log
```

## 设计权衡

- 支付来源采用“规范化后精确匹配配置域集合”：统一大小写、尾部根点、端口、scheme/path、userinfo；不做后缀/子域通配，`pay.example.test.evil.com` 等仿冒一律拒绝。放宽/收紧来源只需调整 `ScriptConfig.PaymentHosts`。
- 预算以部署配置为准（题面单测用 4/64 的紧预算验证机制），但构造器强制收敛到 32/65536 的验收硬上限，配置更大也不会突破。
- 所有策略判定为失败闭合：页面未知返回 `ErrUnknownPage`，只读返回 `ErrReadOnlyPage`，其余策略违规返回 `Decision=block` 与稳定原因码且 Go error 为 nil（调用方据此拒绝执行并记录报告）。
