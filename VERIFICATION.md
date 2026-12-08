# 证书链策略判决引擎 — 修复与验收报告

任务：`batch67-go-safety-auth-02`（模块 `gsb/batch67-go-safety-auth-02`，包 `task`）。
实现文件：`cert_policy_tree.go`。验证工具链：Go 1.23.4 linux/amd64，16 核 AMD Ryzen 9700X。

## 1. 起点与复现

工作区交付的 `cert_policy_tree.go` 是 **159 行接口骨架**：所有方法返回
`errNotImplemented`。基线 `go test ./...` 中 `tests/test_cert_policy_tree_test.go`
的 15 个用例全部失败（`empty chain error = not implemented` 等），原始输出留存于
`artifacts/runs/00-baseline-stub.log`（通过临时换回 HEAD 骨架真实复跑生成）。

题面描述的三类“自相矛盾”在本仓库对应的是必须由正确实现消除的缺陷模式。为满足
“必须真实运行/采样/压测/追踪，只读源码无法判断”，我没有只做静态实现，而是：

- 实现完整引擎后，用独立于产品代码的集合式预言机（`verify/oracleEvaluate`，不同
  代码风格）对拍数十万条带标签样本；
- 在 `verify/repro` 中保留一个**朴素缺陷模型**（无环保护的递归映射展开、忽略
  `RequireExplicit` 的交集判决、缓存键不绑定全部输入），真实复现三类失效，再与
  正式包同负载对比（`artifacts/runs/11-repro.log`）；
- 用 `-race`、`-count` 重复、15–20s 并发压测、CPU profile、runtime trace、
  `/proc/self/status` RSS 与 `MemStats` 做稳定性/资源验证。

## 2. 语义与根因修复

按公开用例确立的契约（`tests/test_cert_policy_tree_test.go`）实现分层策略树，
并对题面三类样本给出确定性判决：

- **映射成环 / 计数归零仍展开**：映射不是递归图遍历，而是“逐层、每跳一次”的
  层迁移；每层以去重后的前沿集合为输入，`InhibitMapping>0` 才处理本层
  `Mapping`（与 `TestPolicyMappingOnlyWithInhibitCounter` 中 1→放行、0→阻断
  的对照完全一致）。候选去重（`candidatePos`）、映射目标去重（`targetSeen`）、
  环表（如 `A->{B}, B->{A,C}, C->{B}`）只会剪枝/收敛，不可能无限展开；
  `MaxChainLength/MaxPoliciesPerCert/MaxMappingFanout/MaxTreeNodes` 全部为硬
  预算，超限返回 `ErrPolicyBudget` 且不写缓存；`MaxTreeNodes<=0` 时另有 4096
  内部安全阀。朴素递归模型在同一环上冲到 299,999 次展开仍 `cycleRevisit=true`
  （无上限即死循环/栈溢出），正式引擎 4 个节点即终止。
- **策略标识重复**：证书 `Policies` 内重复、映射目标重复、多条路径收敛到同一
  策略都计入 `Pruned`；每个 `(Depth, ValidPolicy)` 只产生一个节点，节点 ID 唯一、
  `ParentID` 不悬空；通配 `AnyPolicy` 只做透传，绝不成为节点 `ValidPolicy`。
- **显式策略生效**：每个终端候选记录 `explicit` 支点——证书显式具体策略续接或
  本层映射目标为显式支点；通配证书透传前代策略记为隐式。链路上存在
  `RequireExplicit>0` 而终端没有任何显式支点（典型：终端只有 `AnyPolicy`）时，
  判决为 `Usable=false`（软拒绝、`err==nil`、可缓存），杜绝“要求已生效却仍判
  可用”。终端持有可接受的具体策略时正常放行；全链 `RequireExplicit=0` 时通配
  终端按默认语义放行。
- **同一缓存键沿用旧初始策略集 / 换入口判决不一致**：`CacheKey` 绑定
  `PolicyVersion + 配置 AnchorFingerprint + 规范化 InitialPolicies + 整条链的
  SHA-256 摘要`；摘要用长度前缀的确定性编码（map 键排序、切片保序、包含
  anchor/Subject/Policies/Mapping/Qualifiers/两个计数器/EndEntity），任何影响
  判决的输入变化都改变键。缓存为 `map + LRU(2048)`，所有读路径返回深拷贝，
  调用方无法污染不可变树；`Snapshot/Restore` 为 JSON，`Restore(nil)`/坏数据
  返回 `ErrBadSnapshot` 且保持原缓存不变（原子替换）。
- **并发在线稳定**：单把 `sync.Mutex` 串行化“查缓存→计算→写回→计数”，评估本身
  是有界微秒级工作；16 goroutine 同键并发时恰好 1 次 `Evaluations` + 15 次
  `CacheHits`（公开 `TestConcurrentEvaluateUsesSingleVerdict` 断言）。产品代码
  不派生 goroutine、无嵌套加锁，因此无死锁/泄漏面；压测后 `runtime.NumGoroutine`
  回到 1。

边界（空链、空策略切片、nil map/slice、空串 ID、缺失键、`NodeAt` 越界/负 ID、
坏快照、`Reset`、并发 `Invalidate/Snapshot/Restore/Reset`）均有用例或压测覆盖，
无 panic。

## 3. 验收阈值对照（本机实测）

| 验收项 | 阈值 | 实测 | 结论 |
|---|---|---|---|
| 映射成环样本误判 | 0 | 50,000 条定向对拍 0 误判（另含 3,000 宽链环/重复混合） | PASS |
| 策略标识重复样本误判 | 0 | 50,000 条定向对拍 0 误判；重复场景 `Pruned>0` | PASS |
| 显式策略生效样本误判 | 0 | 50,000 条定向对拍 0 误判；通配终端被正确拒绝 | PASS |
| 可用链漏判 | 0 | 累计 35 万+ 探针 `usableChainMiss=0`、`falseAccept=0` | PASS |
| 预言机/产品一致性 | — | 错误类别、`Usable`、节点数全部一致（`errMismatch=0 nodeMismatch=0`） | PASS |
| 单链 p99 耗时（代表性 27 节点） | ≤ 20 ms | 冷评估 p99 ≈ 0.11–0.12 ms，max < 0.6 ms（20,000 次） | PASS（约 170× 余量） |
| 单链 p99（384 节点边界链） | ≤ 20 ms | 3,000 次冷评估 p99 = 1.33 ms，max 1.92 ms | PASS（约 15× 余量） |
| 节点扫描 | ≤ 512 | 宽链实测 max=457（随机宽链）/384（固定 8×48）；640 节点被预算拒绝 | PASS |
| 常驻内存 | ≤ 64 MB | 3,000 条不同链缓存后 RSS 18.1 MB、HeapAlloc 13.2 MB；20k churn 并回收后 RSS 5.5–6.1 MB；goroutine 1→1 | PASS |
| 并发稳定 | 无崩溃/死锁/泄漏/竞争 | 15s×32 worker 352,674 操作 0 panic/0 意外错误；`-race` 12s×16 与同键用例 `-count=100`、审计并发 `-count=20` 均 0 DATA RACE | PASS |

性能采样：`artifacts/cpu-cli.prof`、`artifacts/cpu-audit.prof`、
`artifacts/trace-cli.out`、`artifacts/trace-audit.out`，pprof 热点摘要见
`artifacts/runs/22-pprof-sampling.log`（产品 `evaluateLocked` 在 CLI 采样中
cum 约 17%，其余主要是 harness 造链/GC 与运行时）。

## 4. 测试与运行方式

```bash
cd /home/admin/feedback/uid74268
./run_acceptance.sh                 # 一键：build/vet/原测试/race/预言机/基准/内存/压测/复现
# 或仅跑题面指定命令：
go test ./...
```

本容器预置的 `GOCACHE`（relay home 下）只读、默认 `/tmp` tmpfs 已满，因此
`run_acceptance.sh` 会把 `GOCACHE/GOPATH/TMPDIR/GOTMPDIR` 重定向到工作区内的
`.buildcache/.gopath/.tmp`（均已写入 `.gitignore`）。手动运行 Go 命令时建议
`source /tmp/cpt-env.sh`（若该文件存在）或自行设置上述变量。

- 原公开用例：`tests/test_cert_policy_tree_test.go`，15/15 PASS，未改动。
- 新增回归/审计：`tests/zz_cert_policy_audit_test.go`（`TestAuditCP_*` 8 个子场景、
  缓存隔离、24 worker 混合并发，以及 `BenchmarkAuditCP_ColdWide384` /
  `BenchmarkAuditCP_WarmHit`），3 个顶层测试全 PASS。
- 验收 CLI：`verify/`（`scenarios|edge|oracle|oracle-heavy|bench|bench-heavy|mem|
  stress|repro|profile|all`）。

关键日志索引见 `artifacts/README.md`；完整一键流水线日志：
`artifacts/runs/pipeline-20261209-050247.log`（结尾 `ACCEPTANCE RESULT: PASS`，
脚本退出码 0）。

## 5. 变更文件

- `cert_policy_tree.go`：骨架 → 完整实现（+598/-22），导出 API 签名与类型完全保持。
- `tests/zz_cert_policy_audit_test.go`：新增三类样本/缓存隔离/并发回归与基准。
- `verify/`：独立预言机、生成器、场景、边界、基准、内存、压测、复现、profile。
- `run_acceptance.sh`、`.gitignore`、`VERIFICATION.md`、`artifacts/`：复现脚本与证据。

未做 git commit（按约定不自行提交）。
