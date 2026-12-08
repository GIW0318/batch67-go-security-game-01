# Backstab Sector Judge — 实现与真实验证报告

任务：`batch67-go-game-dev-14`（Go module `gsb/batch67-go-game-dev-14`，包 `task`）。
交付文件：`backstab_sector_judge.go`（原文件全部方法为 `errNotImplemented` 桩，已整体实现；导出类型、错误哨兵与函数签名保持不变）；新增 `verify/` 独立验证 harness（`package main`，含差分预言机、缺陷复现模型、叙事场景、边界矩阵、基准、并发压测、profile/trace 与可被 `go test ./...` 执行的验收测试）、根包白盒几何差分测试 `backstab_sector_judge_oracle_test.go`、graded 包验收测试 `tests/zz_backstab_acceptance_test.go` 与一键流水线 `scripts/run_acceptance.sh`。
环境：Go 1.23.4 linux/amd64，16 核 / WSL2；全部命令在本机真实执行，日志与 profile 保存在 `artifacts/acceptance/`。

> 本容器默认 `GOCACHE` 指向只读目录，复现命令前需 `export GOCACHE=/tmp/gsb-backstab-gocache GOPATH=/tmp/gsb-backstab-gopath GOTMPDIR=/tmp`（脚本已内置默认值）。

## 一、结论速览（两个验收阈值同时满足）

| 验收项 | 阈值 | 真实运行实测 | 结论 |
| --- | --- | --- | --- |
| 目标一：每条命中按自身命中瞬间朝向快照判定 | 误判 0；扇区角不超过配置后背总角 | 黑盒协议差分 1,200 trials × 32 = **38,400** 命中（每 trial 仅 1 次 `SubmitFrame`）+ 几何采样 20,000 帧 × 32 = **640,000** 探针 + 边界定点 **90** 例；根包白盒直接差分 **2,000,000** 探针；`mismatches total=0`（geometry/protocol/threat/freeze-after-turn/restore/boundary 全 0） | 达标 |
| 目标一：扇区角度口径 | 判定锥张角 ≤ `RearSectorDegrees` | `R∈{1,2,30,45,60,90,120,150,179,180}` 随机矩阵 + 精确边界表；被判背后的最大偏角恰为半张角（R=120 时 `maxRearDev=60.000000°`），越界探针一律判正面；边界含等号（1e-9° 数值容差） | 达标 |
| 目标二：同帧 32 条一次批量提交判完、调用次数 1 | 32 条 / 1 次调用 | 3,000 个 32 命中帧：`batch_submit_calls=3000`（每帧恰好 1 次 `SubmitFrame`），`outcomes_all_32=true seq_sorted=true all_rear_verified=true`；纯调用延迟 p50=5.79µs / p95=85.96µs；驱动侧吞吐 ≈ 2.49e6 hits/s；单批 10,000 条 1 次调用 1.62ms | 达标（数量级余量） |
| 并发在线稳定性 | 无崩溃/死锁/泄漏/race | `-race` 15s×16 worker（含 687 次 Snapshot/Restore 混合）：帧调用 6,978、帧内命中 107,968、单发 3,356、转身 2,684、移位 1,724；`panics=0 unknown=0 other_errors=0 invariant_errors=0`，goroutine `1→1`，日志无 `DATA RACE`；常规 20s 浸泡：35,316 帧调用 / 868,000 帧内命中 / 3,411 快照恢复，同样 0 错误、goroutine `1→1`；`go test -race ./...` 全绿，`TestStressMixedConcurrency -race -count=3` 全过 | 达标 |
| 刁钻边界 | 空值/重复/越界/时序交错不退化 | `RunEdgeMatrix` **40/40**、`RunScenarios` **43/43** 断言全过；几何 fuzz 15s 634 万次 + 25s 984 万次无失败；9 种损坏快照全部 `ErrBadSnapshot` 且原状态不变 | 达标 |
| 原始 15 条用例 | 真实全绿 | 实现前基线 `artifacts/acceptance/baseline-stub.log`：15 条全部 `not implemented` FAIL；实现后 `go test ./... -count=1/5/10` 与 `-race` 全部 `ok`，未改动/跳过/删改任何原始测试 | 达标 |
| 缺陷复现对照 | 能在真实运行中复现题面故障类 | 同协议缺陷模型（整帧复用首条目标快照 / 转身後按当前朝向重算 / 仇恨单侧 / 记录按序号丢失）6,400 探针：`verdict_mismatches=2053 record_drift_after_turn=781 missing_records=420 one_sided_threat_events=1289`；真实裁定器同协议 `mismatches=0` | 复现并定位 |

一键流水线最终输出 `ACCEPTANCE_SCRIPT_OK`，34 条阈值断言全部 `ASSERT_OK`（`artifacts/acceptance/acceptance-summary.txt`、`artifacts/acceptance/script-run.log`）。

## 二、题面症状 → 根因 → 机制性修复

题面四类现象在桩代码中尚无实现；按任务要求，先用独立“缺陷模型”在真实运行中复现同一故障类（`verify/defective.go`），再把正确不变量固化进生产实现（`backstab_sector_judge.go`）：

1. **倍率时有时无、记录整条缺失**：根因是把“整帧/跨命中共享的可变朝向或临时状态”当作判定依据，且追加记录与统计/仇恨不在同一临界区。修复：所有状态由单一 `sync.Mutex` 保护；`SubmitFrame` 在锁内先复制并按 `Seq` 升序排序（`backstab_sector_judge.go:360`），整单校验通过后逐条 `adjudicateLocked`（`backstab_sector_judge.go:393`），每条命中都**重新读取自己目标**的 `Pos/Facing` 做一次不可变裁定，绝不复用上一条命中的快照；背刺事件与记录、统计、仇恨在同一临界区一次性提交，append 与 `recordSeq` 索引同步建立（`backstab_sector_judge.go:449` 附近），不存在“判了但没记录”的窗口。
2. **命中后立刻转身，同一命中被改判正面**：根因是裁定结果或记录在查询/重载时按“当前朝向”重算。修复：扇区结论只在提交瞬间计算一次，`Damage/Multiplier/Immune/ThreatTransfer/Tick` 直接冻结进 `BackstabRecord`（类型本身不含朝向，也没有任何查询路径重算几何）；`Record/Records` 只返回冻结副本；`SetFacing/SetPosition` 只影响此后命中。场景 S1 用“背后点命中 → 目标转身 180° → 旧记录仍是 200%/100 伤害、新同点命中按新朝向判正面”的确定性序列验证（`artifacts/acceptance/scenarios.log` 中 `S1-*` 4 条）。
3. **仇恨只加攻击者、目标不扣减**：修复为双侧对称记账：`transfer = floor(target.Threat * ThreatTransferPercent/100)` 且以目标当前仇恨为上限，`target.Threat -= transfer` 与 `attacker.Threat += transfer` 使用同一金额（`backstab_sector_judge.go:425` 附近）；限时加成 `extra = floor(transfer*ThreatBoostPercent/100)` 作为独立 `boostToken{FramesLeft, Extra}` 入账，`Advance` 到期按入账精确值扣回（`backstab_sector_judge.go:256`），多段命中叠加也无漂移（场景 S3 精确推演 `55→86→71→61`、目标 `70→49`、转移总额 51）。
4. **重载后朝向与扇区按当前朝向重算**：`Snapshot` 在锁内序列化绝对状态（配置、tick、lastSeq、全部参战者含仇恨、冻结记录、加成账本、统计）；`Restore` 先完整解码与校验（版本、配置合法性、朝向非零、记录序号不重复），全部通过后才在锁内整体替换，坏数据返回 `ErrBadSnapshot` 且原状态不变（`backstab_sector_judge.go:315`）。场景 S4 与 9 种损坏快照矩阵验证原子性；协议差分中每个 trial 都做“快照→新实例 Restore→威胁/记录/统计逐字段一致→推进到期后基线一致”。

**扇区口径**（由原始用例 `TestHitPointOutsideSectorIsNormal` 与 `TestRearHitIsBackstab` 唯一确定）：`RearSectorDegrees` 是背后锥区**总张角**，以目标朝向反方向为中心、半张角 `R/2`；判定用单位向量点积求与背后轴偏角，边界含等号并加 `1e-9°` 数值容差（`backstab_sector_judge.go:529`）。接触方向零长度（命中点与目标重合）或非有限值时保守判非背刺，不 panic。

**免疫语义**：目标 `Category` 命中 `ImmunityCategories`（boss/elite）时几何背刺仍成立（`Backstab=true`、计入 `Backstabs` 与 `ImmuneBackstabs`、保留 `Immune=true` 记录），但增伤不生效（`Multiplier=100、Damage=BaseDamage`）；`Combatant.ThreatImmune=true` 时跳过该次仇恨转移，两侧均不动。场景 S5 覆盖 boss（500 仇恨：转移 150、加成 75，`boss 500→350`、攻击者 `0→225`，Advance(3) 后 `150`）与威胁免疫 ward。

## 三、真实采样中定位到的两个 harness 自身问题（非生产缺陷）

- 64 万几何采样首轮出现 **1 条** `seq 9886 got=true want=false`。用全精度调试复现（保留 shuffle 与同一随机流）定位：该探针是边界加密随机抖动抽到的 `delta=60.000000000493777°`（名义边界外约 `4.9e-10°`），生产实现的 `1e-9°` 包含容差判背后，而独立预言机当时用 `1e-12 rad`（≈`5.7e-11°`）更紧，二者容差口径不一致导致差分假阳性；两套数学形式（生产：点积+acos；预言机：atan2 全角差）对该点的实际偏角计算完全一致（`60.000000000493728°`）。处理：把预言机容差对齐到同一规格口径 `1e-9°`，并把边界抖动的最小幅度抬到 `1e-7°` 以避开容差带；重跑 640,000 探针 **0 误判**（`artifacts/acceptance/run-oracle.log`）。
- 边界矩阵首轮把 `+1e12`（朝向 +X 的正前方）误命名为 rear、`-1e12`（正后方）误命名为 front，真实裁定器输出的几何结论正确；修正 harness 期望后 40/40 通过（`artifacts/acceptance/run-edge.log`）。

## 四、验证工具链与复现命令

```bash
cd /home/admin/feedback/uid74340
export GOCACHE=/tmp/gsb-backstab-gocache GOPATH=/tmp/gsb-backstab-gopath GOTMPDIR=/tmp

go test ./... -count=1                 # 原始 15 条 + 根包 200 万几何差分 + tests/zz 7 条 + verify 6 条
go test ./... -count=10               # 反复运行
go test -race ./... -count=1          # 竞态检测
go test . -run '^$' -fuzz=FuzzZZRearSector -fuzztime=25s   # 几何 fuzz

go run ./verify oracle                 # 38.4k 协议差分 + 640k 几何采样 + 90 边界，三个 0
go run ./verify scenarios              # 43 条叙事确定性断言
go run ./verify edge                   # 40 条边界矩阵
go run ./verify defective              # 缺陷模型复现对照
go run ./verify bench 3000             # 目标二：32/批、调用计数 1、分位延迟、万级大批
go run ./verify stress 15s 16          # 并发浸泡（含快照恢复混合、泄漏与不变量）
go run -race ./verify stress 15s 16    # race 下并发稳定性
go run ./verify profile artifacts/acceptance  # CPU/mem/trace 采样
bash scripts/run_acceptance.sh         # 一键全量流水线 + 34 条阈值断言，末尾 ACCEPTANCE_SCRIPT_OK
```

证据文件（`artifacts/acceptance/`）：`baseline-stub.log`（桩基线 15 FAIL）、`unit.log`/`repeat-count5.log`/`repeat-count10.log`/`race.log`/`race-full.log`、`verify-tests.log`、`oracle.log`、`scenarios.log`、`edge.log`、`defective.log`、`bench.log`、`bench-profile.log`、`bench-cpu.pprof`/`bench-mem.pprof`/`bench-trace.out`/`cpu-top.txt`、`profile.log`/`verify-cpu.pprof`/`verify-mem.pprof`/`verify-trace.out`、`stress-race-15s.log`、`stress-normal-20s.log`、`race-stress-count3.log`、`fuzz-geometry.log`、`trace-check.txt`（HTTP 200）、`gofmt.txt`/`vet.log`（均空）、`acceptance-summary.txt`、`script-run.log`。

## 五、设计约束遵守说明

- 批次路径是**一次** `SubmitFrame` 调用完成排序与逐条判定（允许的权衡），没有退化为 32 次 `SubmitHit`；harness 以驱动侧调用计数与 3,000 帧实测证明“每帧调用次数 1”。
- 每条命中在裁定函数内独立查找自己的目标并读取当前朝向快照，不存在帧级/上一条命中快照复用；多目标、乱序、同帧 32 条协议由差分预言机逐条核对。
- 并发只用一把互斥锁、无通道、无后台 goroutine，裁定器本身不产生常驻 goroutine，因此无死锁/泄漏面；压测 worker 全部 `WaitGroup` 回收。
- 未改动 `tests/test_backstab_sector_judge_test.go` 与任何导出 API；新增测试与 harness 均为独立文件/包。
