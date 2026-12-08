# MacLearningFloodGate — 实现与真实验证报告

任务：`batch67-go-safety-vuln-05`（Go module `gsb/batch67-go-safety-vuln-05`，包 `task`）。
交付文件：`mac_learning_flood_gate.go`（原文件全部 API 为 `errNotImplemented` 桩，已整体实现；导出 API、类型、错误哨兵与常量签名保持不变，`tests/` 原 14 条测试未改动）。
验证 harness：`floodverify/`（独立 `package main`：朴素缺陷基线 A/B 复现、8 个确定性验收实验室、75 项边界矩阵、并发 soak、CPU/trace 采样、基准，以及可被 `go test ./...` 直接执行的验收测试）。
运行环境：Go 1.23.4 linux/amd64，AMD Ryzen 7 9700X（16 逻辑核）。所有数字均为本机真实执行产物，日志在 `artifacts/`。

## 一、验收阈值对照（同时满足）

| 验收项 | 阈值 | 实测（真实运行/压测） | 结论 |
| --- | --- | --- | --- |
| 越界泛洪帧数（冻结或越水位时未知帧发到白名单外端口） | 0 | 全规模 `accept` 8 实验室共驱动 625,668 帧、其中 611,898 个触发受限策略，逐帧对照黑盒预言机，`OOB=0`、`policyMismatch=0`；前 7 实验室另跑 3 次重复结果完全一致（`artifacts/accept-repeat-1.log` 等），终态复跑见 `artifacts/final-validation.log` | 达标 |
| 表项总数 | ≤ 4096 | `cap-churn-4096-lru` 实验室 `maxTable=4096`（306,976 帧、303,009 个受限帧全程逐帧断言 `TableSize()≤4096`）；所有配置矩阵上限均为配置 `MaxEntries` | 达标 |
| 未达每端口上限的正常端口学习阻断 | 0 | `budget-4096-perport`：6 个健康端口各 64 个源（上限 128）先建表、风暴中多轮全量刷新，`healthyBlocks=0`，384 条健康动态条目终态全部可查；`coexist-midstorm-new-healthy` 更在 512 表贴顶、攻击持续 churn 时向 3 个健康端口中途注入 120 个全新源，全部经动态 LRU 让位后 `learned`，`healthyBlocks=0`（60,480 帧） | 达标 |
| 静态/已认证条目保留率 | 100% | 各实验室预置 24/48/128/8 条受保护绑定，每 4096 帧与终态逐条 `Lookup` 校验 MAC/端口/Kind，`protectedLost=0`；4096 churn 档发生 4,352 次淘汰，淘汰对象全部是动态 LRU | 达标 |
| 原 14 条契约测试 | 全绿 | `go test ./...`、`go test -race ./...`、`go test -race ./tests/ -count=3/5`、`go test ./tests/ -count=20`、`go test ./... -count=10` 全部 `ok` | 达标 |
| 并发在线稳定 | 无崩溃/死锁/泄漏/race | 20s soak（`artifacts/stress-20s.log`）：16,045,910 操作 / 10,910,916 帧，`panics=0 invariantBad=0 snapshotErrors=0 restoreErrors=0`，goroutine `1→1 delta=0`，堆 202→313 KiB；端到端脚本在邻居会话争用下复跑为 13,363,378 操作 / 9,085,930 帧（总日志 `artifacts/run-checks-20261209-041212.log`）；`go run -race ./floodverify stress 12s`（`artifacts/stress-race-12s.log`）：1,091,592 操作 / 742,021 帧，`DATA RACE=0`、零异常；最终 `go test -race ./... -count=1` 全绿（`artifacts/final-validation.log`） | 达标 |
| 刁钻边界 | 空值/重复/越界/时序交错不退化 | `edge` 矩阵 75 项断言全过（`go run ./floodverify edge`）：空/非法 MAC、4 种 MAC 写法别名、重复绑定幂等与冲突、端口 0/-1/N+1、快照 nil/空/乱码/错版本/篡改端口且失败回滚、回拨 tick、observing 阻断、`1<<62` 大 tick、负 tick、MAC 移动、同口过滤、8×500 并行突发 | 达标 |
| 性能采样 | 不拖垮在线路径 | `BenchmarkProcessFrameChurn` 200,000 次测得 `795.8 ns/op`（独占采样）与 `1160 ns/op`（脚本并发争用下），单次含双 MAC 规范化+锁+表操作；CPU profile/trace 见 `artifacts/cpu-bench.prof`、`artifacts/cpu-flood.prof`、`artifacts/flood-trace.out`，热点为字符串 MAC 规范化（`canonicalMAC`+`fmt`），表判定、LRU 与泛洪集合均为 O(端口数/小集合) | 达标 |

## 二、题面故障的运行时复现（不是只读源码推断）

`floodverify/repro.go` 内置一个**故意保留题面三类缺陷的朴素基线**（全局单表、LRU 可淘汰任意条目含静态、未知帧永远向所有其他端口泛洪、无端口冻结/观察/升级），与修复实现回放**同一条确定性随机风暴流**（20,000 帧，种子 20261209，全部从攻击端口 5 涌入随机源/目的）：

```
naive:  frames=20000 unknown=20000 fullFloodAllPorts=20000
        oobFramesAtWater=19821 protectedEvictedByLRU=24 protectedLostAtEnd=24 maxTable=256
fixed:  maxTable=204(=80%水位) final=204 permanentFreezes=1
        OOB=0 policyMismatch=0 flagBad=0 healthyBlocks=0 protectedLost=0 errors=0
[PASS] reproduction confirms baseline symptoms at runtime: 20000 all-port floods, 24 protected bindings destroyed
[PASS] fixed implementation on identical stream: OOB=0 protectedRetained=24/24 maxTable<=256
```

这在真实运行中定位了三个根因机制：① 泛洪决策没有“保护态白名单”；② 淘汰集合未区分受保护 Kind；③ 冻结只有一次性定时、到期立即恢复学习，没有观察期与惩罚升级。`go test ./floodverify -run TestReproductionNaiveVsFixed` 把该 A/B 对比固化为回归测试。

## 三、修复设计（不变量）

全部状态由一把 `sync.Mutex` 保护，所有导出方法均为并发安全；无后台 goroutine、无定时器，时间推进由 `ProcessFrame` 懒求值入端口与显式 `EvaluatePorts` 驱动（`mac_learning_flood_gate.go:359`、`:538`）。

1. **泛洪白名单硬边界（目标一）**：未知目的帧先查目的表；未命中时，只要入端口处于 `frozen/observing` 或全表占用 `len(entries) >= MaxEntries*Permille/1000`，输出集合严格等于 `配置 AuthenticatedPorts ∪ UplinkPort` 再剔除入端口，升序去重（`forwardLocked`，`mac_learning_flood_gate.go:460`）。非保护态才泛洪全部其他端口。白名单只来自配置字段（与原测试 `TestFrozenPortRestrictsUnknownDestinationFlood`、`TestGlobalWatermarkFreezesOffendingPort` 的 `wantPorts(..., 2, 4)` 口径一致），静态/MAC 认证条目本身不扩张泛洪端口集合。`FrameResult.Protected` 与该策略逐帧一致。
2. **容量与保留率（目标二）**：表为 `map[canonicalMAC]*TableEntry` + 仅含动态条目的 `container/list` LRU（`mac_learning_flood_gate.go:130`）。新学习按“已存在刷新/移动 → 端口冻结 → observing → 每端口窗口上限 → 硬容量淘汰 → 水位软门”的顺序裁决（`learnSourceLocked`，`:403`）。硬容量满时只淘汰 LRU 末尾的 `KindDynamic`；`KindStatic/KindAuthenticated` 永远不进 LRU、永不被淘汰（`:311`）。水位到达即阻断新学习（`table_watermark`）并对**尝试越界的入端口**计惩罚冻结，而不是全局误杀健康端口；`MaxEntries` 是不可越过的硬上界。
3. **反 flap 状态机**：`normal → frozen`（超限/越水位触发，时长 `FreezeBaseMs * 2^(penalties-1)`，封顶 `FreezeMaxMs`，`:258`）→ 到期 `observing`（`ObservingMs` 内继续阻断学习并清零窗口计数，`:337`）→ `normal` 开新窗口；惩罚累计，达到 `MaxPenalties` 即 `permanent+alert`，任何大 tick 都不再释放（与 `TestPenaltyCapKeepsPortFrozenPermanently` 一致）。这消除了“冻结一结束立刻恢复学习、下一轮拖垮表”的循环。
4. **预算可分配但双阈值不互斥**：每端口窗口上限与全表水位都是配置项；验收实验室用多种预算分别证明——宽松预算档（4096/水位900/每端口128，健康 6×64）健康学习零阻断且峰值仅 816；极限 churn 档（4096/水位1000/每端口4096，单攻击口 30 万随机源）表精确贴顶并靠动态 LRU 持续周转，受保护 128 条零丢失；共存档（512/水位1000，风暴中途注入 120 个健康新源）在硬容量下靠淘汰动态条目为健康流量让位，零阻断。另含 4 组边界配置矩阵（4 口默认形、16 口 cap=1、32 口 128 表、2 口最小形）全部 OOB=0。
5. **边界与快照**：MAC 规范化接受冒号/横杠/大写/Cisco 点分/12 位裸 hex 并统一为小写冒号，空值与非法组返回 `ErrInvalidMAC`；端口严格 `1..PortCount`，越界包装 `ErrInvalidPort`+`ErrInvalidFrame`。快照为带 magic/version 的 JSON（表、LRU 顺序、端口惩罚/窗口/永久位、计数器），`Restore` 先完整解码校验再在锁内原子换态；nil/空/坏 JSON/错版本/篡改端口均返回 `ErrBadSnapshot` 且不改变现状（`Snapshot` `:567`、`Restore` `:596`）。

## 四、一键复现

```bash
cd /home/admin/feedback/uid74318
# 本沙箱默认 GOCACHE 路径只读，脚本默认把缓存放到工作区 .buildcache（大盘）
bash floodverify/run_checks.sh full     # 约 1 分钟：race 契约×3、全量/race 测试、
                                        # A/B 复现、75 项边界、全规模验收、20s+race12s 压测、profile、bench
# 或分步：
go test ./... -count=1
go test -race ./... -count=1
go run ./floodverify repro              # 朴素基线 vs 修复的同流 A/B
go run ./floodverify edge               # 75 项边界矩阵
go run ./floodverify accept             # 8 个全规模验收实验室（阈值断言）
go run ./floodverify stress 20s         # 12 worker + 快照/恢复生命周期 soak
go run -race ./floodverify stress 12s   # race 下并发稳定性
go run ./floodverify profile            # 产出 artifacts/cpu-flood.prof、flood-trace.out
```

关键日志：`artifacts/final-validation.log`（最终一轮 fmt/vet/普通+race 全测/契约 race×5/edge/repro/8 实验室）、`artifacts/run-checks-20261209-041212.log`（端到端脚本总日志）、`artifacts/accept-full.log`、`artifacts/accept-repeat-1..3.log`、`artifacts/stress-20s.log`、`artifacts/stress-race-12s.log`；edge/repro 完整输出已并入总日志。

## 五、诚实说明

- 为满足“反复运行/采样/压测/追踪”，新增的 `floodverify/` 是自带断言的验证程序与 `go test` 钩子；它不改变根包 API，评分方原有的 `go test ./...` 会同时运行原 14 条与新增验收测试（默认约 1 秒；并发 soak 钩子 0.7s，`-short` 可跳过）。
- 策略取舍：`observing`  probation 窗口内仍按受限白名单泛洪（输出是白名单子集，不会产生任何越界帧），学习保持阻断；恢复 `normal` 后才恢复全泛洪与新学习窗口。这比题面最低要求（仅 frozen/水位受限）更保守，且与三阶段状态机测试一致。
- 验证期间共享 `/tmp` tmpfs 被其他并行会话写满导致一次沙箱启动 ENOSPC；已改用工作区内 `GOCACHE/GOTMPDIR`（`.gitignore` 已忽略 `.buildcache/`、`.tmp/`），未清理任何其他会话的文件。
