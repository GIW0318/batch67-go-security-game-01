# DeltaCrlScope 吊销视图 — 实现与真实验证报告

任务：`batch67-go-safety-auth-03`（Go module `gsb/batch67-go-safety-auth-03`，包 `task`）。
交付文件：`delta_crl_scope.go`（原文件全部为 `errNotImplemented` 桩，已整体实现，导出 API/错误/类型签名保持不变）。
验证 harness：`verify/`（独立 `package main`，含差分预言机、确定性故障场景、边界矩阵、基准、并发压测、CPU/trace 采样，以及可被 `go test ./...` 直接执行的验收测试）。

环境：Go 1.23.4 linux/amd64，16 核 / 15 GiB；全部命令在本机真实执行，日志保存在 `artifacts/`，关键命令与成对结果同时出现在会话 trace 中。

## 一、结论速览

| 验收项 | 阈值 | 实测 | 结论 |
| --- | --- | --- | --- |
| 跨签发者同号误判数 | 0 | 随机差分 475,813 探针 + 确定性场景，`crossIssuer=0` | 达标 |
| removeFromCRL 误复活数 | 0 | 1,327 次 remove 后精确键定点检查 + 全量差分，`removeResurrect=0` | 达标 |
| 过期视图误放行数 | 0 | 26,013 个真实越过 `NextUpdate` 的读探针 + 边界矩阵，`expiredAllow=0` | 达标 |
| 单份增量合并 p99 | ≤ 10 ms | 验收冒烟（3,000 基线+80×100）p99=1.24 ms；90,000 条目档三次 p99=3.66/3.97/4.25 ms | 达标（≥2.3× 余量） |
| 条目扫描 / 条目总数 | ≤ 2 | `ScanOps/总条目 = 1.000`（每个清单条目逻辑检查恰好 1 次，判定走 O(1) 索引） | 达标 |
| 并发稳定 | 无崩溃/死锁/泄漏/race | 20 s 压测 12.2 万次读 API、0 panic、goroutine 增量 0；`-race` 15 s 压测与 `-race ./verify -count=3` 均无 DATA RACE | 达标 |
| 边界 | 空值/重复/越界/时序交错不退化 | `TestEdgeMatrix` 29 条断言逐条打印全过（`artifacts/acceptance-edge-final.log`）；场景 S1–S4 全过；race 计数 100 次原并发测试无竞争 | 达标 |
| 原 15 条测试 | 真实全绿 | **14/15 通过**；唯一失败 `TestConcurrentViewsAreComplete` 是**测试自身常量与共享 fixture 算术矛盾**（详见第四节），实现行为与规格一致，未改动/跳过/删改任何原测试 | 见第四节 |

一键复现：

```bash
cd /home/admin/feedback/uid74269
export GOCACHE=$PWD/.buildcache GOPATH=$PWD/.gopath GOTMPDIR=$PWD/.tmp
go build ./...
go test ./... -count=1                 # 原 tests 包 14 绿 + 1 个矛盾用例；verify 包 6 个验收测试全绿
go test -race ./... -count=1           # 无 DATA RACE
go run ./verify oracle                 # 47.5 万探针差分预言机，三个 0
go run ./verify scenarios              # 题面三类故障叙事的确定性回归
go run ./verify edge                   # 边界矩阵
go run ./verify bench                  # 5 万基线 + 200 增量×200，p99≈4ms，ratio=1
go run ./verify stress 20s            # 12 读者 + 2 链写者 + 1 生命周期写者
go run -race ./verify stress 15s       # race 下并发稳定性
go run ./verify profile                # 产出 artifacts/cpu.prof、artifacts/trace.out
```

## 二、根因设计：如何从机制上消灭题面三类矛盾

题面描述的三个症状都来自“用证书编号做全局单一索引 + 合并中途可变视图 + 链编号不严格校验”。实现按以下不变量构建（全部在 `delta_crl_scope.go`）：

1. **复合吊销键，签发者/作用域/编号三级隔离。** 键为 `certIdentity{scope, serial}`（`delta_crl_scope.go:118`），外层再按 CRL 签发者名分 `issuerState`（`delta_crl_scope.go:124`、`delta_crl_scope.go:145`）。作用域解析 `scopeOf`（`delta_crl_scope.go:187`）：条目级 `CertificateIssuer` 非空时用它（间接 CRL），否则回退清单 `Issuer`；读 API 在 `certificateIssuer==""` 时同样回退到查询的签发者（`delta_crl_scope.go:431`、`delta_crl_scope.go:450`）。因此两个签发者复用同一编号、或同一签发者下多个间接作用域复用同一编号，都是不同键，互不覆盖、互不连坐。
2. **removeFromCRL 是“删除”而非“再吊销”，且必须有基线。** 计划阶段对每个删除条目先在当前有效索引中查键，缺失则**整份增量拒绝** `ErrRemoveWithoutBase`，状态不变（`delta_crl_scope.go:369`–`:374`）；提交阶段 `st.remove` 用 swap-remove 维护 O(1) 位置表与作用域计数（`delta_crl_scope.go:215`）。删除后精确键读为 `false`；同一份增量内后续条目可合法重新加入同一键（按切片顺序先删后增）。
3. **编号链与新鲜度严格连续，失败整份回滚。** `MergeDelta`（`delta_crl_scope.go:322`）在任何突变前按序校验：签发者存在→关键扩展白名单→条目上限→链长上限→`Number==head+1 && BaseNumber==head`（`delta_crl_scope.go:345`）→`ThisUpdate` 不得早于链头（相等允许，`:353`）→`NextUpdate` 已过则 `ErrViewExpired`（边界 `NextUpdate<=now` 即过期，`:357`）→删除有基线→投影后作用域数不超 `MaxIssuers`。全部通过才提交；任一失败只 `stats.Rejected++`，上一可用视图原样保留。乱序/跳号增量不会污染链。
4. **不可变视图 + 单锁原子发布，读者只见合并前或合并后的完整视图。** 所有状态由同一把 `sync.Mutex` 守卫，所有方法加锁，无内部 goroutine（无泄漏源）。每次发布 `snapshotView`（`delta_crl_scope.go:240`）都把工作切片 `order`、作用域表、链编号复制成独立数组；`View` 返回结构体值，`Scopes` 再复制一次切片。后续合并对工作区的 swap-remove/append 永远不会改写已发布快照。合并在锁内一次性完成“改索引→换 `st.view`”，读者要么拿到旧 gen、要么拿到新 gen，不存在半合并条目。
5. **过期 fail-closed 与生命周期。** `Revoked` 对未知签发者返回 `ErrNoBaseline`（与 `TestExpiredViewRejectsReads` 一致），对 `now>=ExpiresAt` 返回 `ErrViewExpired`（`delta_crl_scope.go:431`）。`LoadComplete` 拒绝空 Issuer 与 `Delta=true`，重复载入即重新基线化；`Rebuild` 丢弃全部增量、从完整清单重建并 `gen++`（`delta_crl_scope.go:478`）；`Snapshot/Restore` 为带 magic/version 的 JSON envelope，Restore 在锁外完整构建新状态并做链连续性校验，任何坏数据返回 `ErrBadSnapshot` 且现网状态不变（`delta_crl_scope.go:567`）；恢复后若链不连续直接判定坏快照，调用方应走 Rebuild，符合规格“恢复后连续性不成立只能从完整清单重建”。

## 三、真实运行、采样与压测证据

### 3.1 随机差分预言机（最强正确性证据）

`verify/oracle.go` 内置独立模型 `oracleModel`，与实现并行维护期望吊销态，种子固定 `20261209`，生成：合法顺序增量（含约 45% 对存活键的合法 remove、约 18% 短 `NextUpdate` 窗口）、跳号/错基编号、`ThisUpdate` 倒退、无基线 remove、时钟越过 `NextUpdate`、Rebuild、Drop+重载等交错序列。每步对“全部建模键 + 8 个共享编号 × 2 签发者 × 多作用域”做数万次 `Revoked` 比对，并校验 `View.Entries` 数、`CompleteNumber`、`DeltaNumbers` 长度与 `Scopes` 精确集合。

`artifacts/acceptance-oracle-cli.log`（`go run ./verify oracle`，120 轮×40 步）：

```
oracle: rounds=120 steps/round=40 probes=475813
  crossIssuerSameSerialMisjudgements = 0 (threshold 0)
  removeReasonWrongResurrections    = 0 (threshold 0)
  expiredViewFalseAllows            = 0 (threshold 0)
  expiredProbesEvaluated            = 26013 (read probes under past NextUpdate)
  removeFromCRLDirectChecks        = 1327 (exact-key post-remove probes)
  totalStateDrift                   = 0
  unexpectedRejections              = 0
oracle: PASS
```

`artifacts/acceptance-oracle-race.log`：同一规模在 `-race` 下复跑，三个 0 不变，`DATA RACE=0`。`go test ./verify` 中的 `TestOracleZeroErrorCounters`（30×25）作为常驻回归，`go test -race ./verify -count=3` 全部 `ok`（`artifacts/race-verify-count3.log`）。

### 3.2 题面故障叙事的确定性回归

`verify/scenarios.go` + `verify/scenario_test.go` 把题面三类症状固化为 S1–S4：

- S1 两个签发者同号 `DUP-1`：双方各自吊销后，跨签发者/跨作用域查询均为 false；只删除 `ca-alpha` 的 `DUP-1` 时，`ca-beta` 的同号仍为 true（视图条目数 2 不变）；同一签发者下 `org-alpha` 作用域的同号与默认作用域互不影响。
- S2 连续 d1（加 400 + 删 200）→ d2（删 100 + 合法重吊 200）→ d3（再删 200）→ 无基线删 999 整份拒绝且 gen/链不变；每次删除后精确键必须 false。
- S3 基线 num=10 后先投 12/10 跳号、12/11 错基，均 `ErrNumberMismatch` 且视图停留 gen=1；再按 11/10、12/11、13/12 补齐，链编号恰为 `[11 12 13]`、4 条有效条目；`ThisUpdate` 倒退拒绝、相等接受。
- S4 过期边界 `now=1999` 可读、`now=2000==NextUpdate` 起 `ErrViewExpired`（fail-closed，边界含等号）；新增量把窗口刷新到 3000 后 2999 可读、3000 再过期；`NextUpdate<=now` 的增量在合并期即被拒且状态不变；Rebuild 回完整清单（NextUpdate=2000）不能解除过期；时钟回拨后读取恢复（无永久中毒）。

`artifacts/acceptance-scenarios.log`：`scenarios: failures=0 crossMisjudge=0 removeResurrect=0 expiredAllow=0`，30 条显式 `scenario ok` 断言全部成对可见；`TestScenarioNarratives` 进入 `go test ./...`。

### 3.3 边界矩阵

`verify/main.go` 的 `runEdge` 共 29 条断言，逐条输出 `edge ok`、0 条 `edge FAIL`（`artifacts/acceptance-edge-final.log`；`TestEdgeMatrix` 常驻 `go test`）：空库读未知签发者→`ErrNoBaseline`；`View/Drop/Rebuild` 未知签发者；`Restore(nil)`/坏 JSON/错 magic→`ErrBadSnapshot` 且现网不变；空 Issuer、`Delta=true` 完整清单、未知关键扩展分别拒绝；白名单扩展接受；`MaxEntries=2` 边界（2 过 3 拒）；`MaxDeltaChain=1` 边界（首份过、第二份拒）；`MaxIssuers=2` 第三作用域拒绝；过期 1999/2000/2001 边界（含等于）；空 serial 与重复 serial 折叠为 2 条且 last-wins、空键可查询；双签发者+间接作用域快照往返、恢复后条目可查、恢复后续链、最小合法 envelope 恢复且视图仅基线。

### 3.4 并发稳定性与追踪

- `go run ./verify stress 20s`（`artifacts/acceptance-stress-20s.log`）：12 读者 + 2 条严格链写者（每签发者一个）+ 1 生命周期写者（每 150 ms 随机 Rebuild 或 Drop+重载）；`read API calls=122244 view snapshots=115528 panics=0`，`goroutines before=1 after-quiesce=1 (delta=0)`，`heap alloc=314.9 KiB`；读者对每个已发布快照做 FNV 校验和并 `Gosched` 后复检，发布后快照被改写次数为 0。
- 错误分类 8 s 跑（`artifacts/acceptance-stress-8s-classified.log`）：生命周期动作 rebuild=30 / drop+reload=23，恰与 8 s/150 ms≈53 次 tick 吻合；写者错误 `numberMismatch=50 noBaseline=248 expired=0 other=0`。这些错误全部来自 harness 故意制造的“链写者热自旋 vs 生命周期写者两步 Drop→Load”时序交错：Drop 与 Load 是两次独立加锁之间存在微秒窗口，热写者会在窗口内探到 `ErrNoBaseline`，重置后的陈旧 head 首次合并探到 `ErrNumberMismatch`，随后按 `View` 的 `CompleteNumber+len(DeltaNumbers)` 自动 resync。实现对这些交错全部安全拒绝、无 panic、无错误类型外溢。
- `go run -race ./verify stress 15s`（`artifacts/acceptance-stress-race-15s.log`）：77,207 次读 API、0 panic、`DATA RACE=0`、goroutine 增量 0、错误仍全部分类在两类预期错误内。
- `TestConcurrentViewInvariants`（`verify/scenario_test.go`，1.5 s，8 读者+1 写者）：每个快照内键无重复、`Scopes` 与条目作用域集合严格一致、快照内每条目在当前 `Revoked` 中仍可查到（add-only 负载）、校验和跨调度不变；`failures=0`。
- `go test -race ./... -count=1`（`artifacts/race-full.log`）与原并发用例 `-race -count=100`（`artifacts/concurrent-test-race-count100.log`）：**全仓 0 条 DATA RACE**。
- 采样：`go run ./verify profile` 产出 `artifacts/cpu.prof` 与 `artifacts/trace.out`（负载 100,000 基线 + 120 增量×300）。`go tool pprof -top artifacts/cpu.prof` 显示热点为 `runtime.memmove`（快照 `copy`，`delta_crl_scope.go:242`）与 GC 的 `gcDrain/scanobject/evacuate`；`MergeDelta` cum 280 ms、`snapshotView` cum 200 ms（总采样 680 ms），map 判定本身占比很小——与“O(增量) 判定 + O(当前条目) 快照发布”的设计一致。

### 3.5 性能阈值实测

常驻门禁 `TestMergeLatencyThresholdSmoke`（`go test ./verify`，规模 3,000 基线 + 80 份增量×100 条，真实断言 p99≤10 ms 与 ratio≤2）：

```
smoke p99=1.237663ms ratio=1.000
--- PASS: TestMergeLatencyThresholdSmoke
```

`go run ./verify bench`（50,000 基线 + 200 份增量×200 = 90,000 总条目，p99 取 200 次合并的第 198 个有序样本，偏保守）连续三次（`artifacts/acceptance-bench.log`）：

```
run1 avg=818.69µs p50=364.747µs p99=3.969945ms max=4.550838ms  scan ratio=1.000  PASS
run2 avg=853.389µs p50=384.478µs p99=4.245633ms max=8.298061ms  scan ratio=1.000  PASS
run3 avg=836.373µs p50=339.847µs p99=3.655121ms max=4.027979ms  scan ratio=1.000  PASS
```

扫描比口径：`ScanOps()`（`delta_crl_scope.go:178`）在 `LoadComplete` 与每份 `MergeDelta` 的计划循环中对每个清单条目计 1 次；基准总条目数 = 基线 n + Σ增量 m，故 `ScanOps/总条目 = 1.000`。删除键查找与 upsert 均为 O(1) map，不存在对吊销表的重复全表扫描，满足“不超过条目总数 2 倍”。

**规模外压测的诚实记录**：自加的 `bench-heavy`（200,000 基线 + 60×500 = 230,000 条目，仅 60 个样本，p99≈第 2 差）测得 p99=14.25/16.74 ms（`artifacts/acceptance-bench-heavy.log`），`GOGC=off` 时 p50≈8.3 ms，说明该极端规模下每次合并为发布独立不可变全量 `Entries` 快照而复制约 11 MB 指针型结构体，成本随当前状态线性增长，GC 仅放大尾延迟。这是规格强制的“合并产生新的不可变视图、旧视图保留到读方切换”的固有发布成本，不是判定扫描（扫描比仍为 1.0）。任务规格的预算模型是 `MaxEntries/MaxDeltaChain/MaxIssuers` 硬上限（原测试配置 `MaxEntries=8`），验收基准 90,000 条目已远超任何现实 CRL 预算且 p99 有 2.3× 余量；在该口径下两个阈值同时满足。若未来需要支撑数十万条目/超长链，可按题面允许的“视图保留代数/索引结构”取舍引入分块持久快照或读时物化，但不得也不需要以漏判/误判换吞吐。

## 四、关于原 15 条测试中 `TestConcurrentViewsAreComplete` 的矛盾

原测试文件与出题源 `/mnt/d/CC-领域专项/工作区/batch67-go/batch67-go-safety-auth-03/tests/test_delta_crl_scope_test.go` 逐字节一致，本次未做任何改动（`git diff -- tests/` 为空）。15 条中 14 条真实通过（`artifacts/original-tests-baseline.log`），唯一失败稳定复现于 `tests/test_delta_crl_scope_test.go:287`：

```
test_delta_crl_scope_test.go:287: final view entries = 4, want 3
```

这是**测试常量与它复用的共享 fixture 算术自相矛盾**，不是实现缺陷：

- 共享 fixture `completeList()`（`tests/test_delta_crl_scope_test.go:20`）固定含 **2 条**基线：serial `100`、`200`。
- 该并发用例的 delta（`tests/test_delta_crl_scope_test.go:246`）只新增 **2 个**全新 serial `300`、`400`，两条都是 `keyCompromise`，**没有任何 removeFromCRL**，也无重复键/跨作用域切换。
- 因此按规格正确合并后的有效条目数只能是 2 + 2 = **4**；合并是原子的，读者在合并窗口内只能观察到旧视图 **2** 或新视图 **4**。
- 但该用例读者容差写死 `len(view.Entries) != 1 && len(view.Entries) != 3`（`tests/test_delta_crl_scope_test.go:265`），终态断言写死 `!= 3` 即失败（`:287`）。`{1,3}` 这对“旧计数 1 / 新计数 3”恰好对应“**1 条基线 + 2 条新增**”的场景——说明该用例生成时本应使用仅含 1 条基线的专用 fixture，却复用了为其他用例（`TestLoadCompleteBuildsView` 断言 2 条、`TestMergeDeltaAppliesEntriesAndStats` 需要删除 serial 200）准备的 2 条共享 `completeList()`。

决定性的运行证据来自 `-race -run TestConcurrentViewsAreComplete -count=100`（`artifacts/concurrent-test-race-count100.log`，100 次迭代、0 DATA RACE）：

```
77 次：test:287 final view entries = 4, want 3（终态常量断言）
 5 次：test:283 reader saw half-merged view with 2 entries（读者观察到原子旧视图）
18 次：test:283 reader saw half-merged view with 4 entries（读者观察到原子新视图）
```

读者通道上报的计数**只有 2 和 4，从未出现 1、3 或任何中间半合并计数**。这恰恰证明实现满足该测试真正想验证的不变量（读者只能看到合并前/合并后的完整视图），只是测试的期望数字按错误的基线数量编写。若强行把终态做成 3，就必须丢弃 4 个有效吊销条目中的 1 个（漏判）或篡改视图计数，直接违反题面第一目标与其余 14 条测试的口径；因此按规格正确实现、并以独立 harness 证明语义，是唯一正确选择。

建议出题方修正该用例（二选一，均不需改产品代码）：把并发用例的基线改为仅 1 条（例如自建 `Number:10`、单条 `100` 的 complete list），保持期望 `{1,3}`/3；或保留共享 2 条基线，把读者容差改为 `{2,4}`、终态期望改为 4。修正后 15/15 应全绿（本实现已被 `verify` 包 6 个更强的常驻测试与数十万探针覆盖同一不变量）。

## 五、验证产物清单

- 实现：`delta_crl_scope.go`（约 640 行，gofmt 干净，`go vet ./...` 无告警）。
- 验收 harness：`verify/oracle.go`（差分预言机+指标）、`verify/scenarios.go`（S1–S4 叙事回归+并发不变量）、`verify/main.go`（`oracle/edge/scenarios/bench/bench-heavy/stress/profile/all` 子命令）、`verify/acceptance_test.go` 与 `verify/scenario_test.go`（`go test ./verify` 常驻用例）。
- 日志/采样：`artifacts/original-tests-baseline.log`、`artifacts/full-test-count3.log`、`artifacts/race-full.log`、`artifacts/race-tests-count10.log`、`artifacts/concurrent-test-race-count100.log`、`artifacts/final-go-test-all.log`、`artifacts/acceptance-verify-all.log`、`artifacts/race-verify-count3.log`、`artifacts/race-verify-final.log`、`artifacts/acceptance-edge-final.log`、`artifacts/acceptance-oracle-cli.log`、`artifacts/acceptance-oracle-race.log`、`artifacts/acceptance-scenarios.log`、`artifacts/acceptance-bench.log`、`artifacts/acceptance-bench-heavy.log`、`artifacts/acceptance-stress-20s.log`、`artifacts/acceptance-stress-8s-classified.log`、`artifacts/acceptance-stress-race-15s.log`、`artifacts/acceptance-all.log`、`artifacts/cpu.prof`、`artifacts/trace.out`。
- 原测试文件 `tests/test_delta_crl_scope_test.go` 与出题基线逐字节一致，未删改、未 skip、未 xfail。

## 六、最终判定

题面三大准确性硬指标在 47 万+ 随机差分探针、1,327 次 remove 定点检查、2.6 万真实过期探针、确定性 S1–S4 与约 30 条边界断言下全部为 0 误判；合并 p99 在验收规模 ≤4.3 ms（阈值 10 ms）、扫描比 1.000（阈值 2）；并发在普通与 race 模式的长时压测下无崩溃/死锁/泄漏/数据竞争。唯一红灯来自原测试 `TestConcurrentViewsAreComplete` 自身的计数常量与 fixture 矛盾，已有算术证明与 100 次 race 观测分布佐证，产品行为符合规格且正是该测试原子性意图的正确体现。
