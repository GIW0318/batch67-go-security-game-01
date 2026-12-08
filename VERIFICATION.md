# 生命偷取折算 Warden — 实现与运行期验收报告

模块：`gsb/batch67-go-game-dev-18`，交付实现：`lifesteal_conversion_warden.go`（包 `task`）。
原始交付物是全部返回 `errNotImplemented` 的桩；本报告记录在真实运行中复现题面缺陷模型、
定位根因、实现修复，并用独立逐事件预言机与运行期计数同时验证两个目标。

## 1. 题面缺陷 → 修复映射

| 题面描述的缺陷 | 根因 | 修复（`lifesteal_conversion_warden.go`） |
| --- | --- | --- |
| 溢出伤害与护盾吸收计入折算基数 | 基数直接用 `Amount` | `eligibleBase`：先减 `Shielded`，再用 `LifeBefore` 截断过量/溢出，负数越界归一为 0 |
| 同秒多段各自吃满单次上限、共享额度失效 | 每事件独立算上限、无窗口增量 | 先过 `PerHitCap`，再用 `stats.WindowApplied` 增量余额过 `PerSecondCap`；全程 O(1)，不重扫历史 |
| 重复上报同一事件被重新折算 | 无幂等去重 | `results[EventID]` 缓存首个结果；重复调用原样返回（结构体相等），只增 `Duplicates`，不写血、不占额度 |
| 减疗未按系数下限截断 | 未钳制 `MaxReductionPercent` | 有效减疗 `min(请求值, MaxReductionPercent)`，等价于治疗系数不低于 `1-MaxReductionPercent/100`；整数向下取整 |
| 超每秒额度部分顺延下一秒 | 超额入队/结转 | 窗口超额直接计入 `Dropped`；`AdvanceFrame` 越过 `WindowFrames` 边界即把 `WindowApplied` 清零，不结转 |
| 免疫偷取目标反而写治疗 | 免疫标志未参与结算 | `immune[TargetID]` 命中时返回 `Immune=true` 全零结果，不碰额度与攻击者生命 |
| 攻击者生命被顶到上限之外 | 写血无上限钳制 | 按 `MaxHealth-Health` 剩余空间做溢出安全钳制写入，`Health` 恒在 `[0,MaxHealth]` |
| 同帧结算顺序与序号无关 | 缺少序号单调校验 | 新事件要求 `Sequence > lastSequence`，否则 `ErrEventOrder`；全部状态变更在同一把互斥锁内原子完成 |

## 2. 结算管线（单次常数步）

`Base = clamp(Amount - Shielded, 0, LifeBefore)`
→ `Converted = floor(Base * rate / 100)`
→ `Reduced = floor(Converted * (100 - min(reduction, MaxReductionPercent)) / 100)`
→ `AfterHit = min(Reduced, PerHitCap)`
→ `Applied = min(AfterHit, PerSecondCap - WindowApplied)`
→ `Dropped = Reduced - Applied`（命中上限与窗口额度的全部超额，精度到 1 点）
→ 提交 `WindowApplied/Applied/TotalHealing/Dropped`，按剩余生命空间钳制写入攻击者池。

`Result.Applied == Result.Healing`（规则授予量）；生命上限截断只体现在 `Health()` 存储值，
与公开用例 `TestStatsTrackEventsAndHealing`（满血注册仍累计 20 治疗）一致。

## 3. 目标一：64 事件 / 128 步（运行期计数）

白盒运行期计数器 `settleSteps` 在真实生产 warden 的两个常数阶段（折算、写入）各计 1 步；
`zz_lifesteal_step_trace_test.go` 直接读取真实对象计数：

```
RUNTIME_STEP_COUNT scenario=default-tight-window events=64 steps=128 budget=128 steps_per_event=2.00
RUNTIME_STEP_COUNT scenario=loose-caps         events=64 steps=128 budget=128 steps_per_event=2.00
RUNTIME_STEP_COUNT scenario=zero-window         events=64 steps=128 budget=128 steps_per_event=2.00
SCALE n=1/2/64/256/1024 -> steps=2/4/128/512/2048（每事件恒 2 步，与历史长度无关）
```

复现 CLI 中刻意带“逐事件重扫窗口”的朴素缺陷基线：64 事件的重扫步数为 **2016**（Σ0..63，二次），
而增量计数的真实 warden 为 **128**。基准（`artifacts/verification/bench-stable.log`）显示
预置历史 64 / 1024 / 65536 条时单结算约 566–623 ns/op（无重扫增长；65536 档的微小上升来自
压测自身把结果表写到数百万条的 map/GC 开销，而非窗口扫描）。

## 4. 目标二：100% 准确率、0 偏差、丢弃精确

- 独立预言机 `verify/oracle.go`（不共用生产代码）按上述公式逐事件重算；
  `verify/acceptance_test.go` 的 36 组种子随机矩阵（6 套配置 × 6 种子 × 320 操作，
  含重复、乱序、空值、越界、护盾/溢出、免疫、减疗钳制、跨帧滚动、快照恢复）逐步比对
  完整 `LifestealResult`、错误类别、`Stats()` 与全部 actor `Health()`，全部一致。
- `verify/large_accuracy_test.go`：**500,000** 个确定性事件（紧上限 + 对抗性基数 + 每 5 事件跨帧）：

```
LARGE_ACCURACY events=500000 immune=5154 result_mismatches=0
health_real=10000000 health_oracle=10000000
heal_totals=3627077/3627077 dropped=120768/120768 stats_equal=true
```

- 手工精算用例 `TestGoal2ExactRecomputeCrafted`、`TestGoal2WindowQuotaNoCarry`
  逐项断言 Base/Converted/Reduced/Applied/Dropped/Healing 与血量轨迹；
  `TestSnapshotCorruptBytesRejected` 覆盖 10 种坏快照且失败后状态不变、可继续结算。
- 复现 CLI（`verify/cmd/repro`）对 12 行对抗脚本逐事件输出
  `artifacts/verification/repro-trace.jsonl`：真实 warden 与预言机 **0 不一致**；
  朴素缺陷基线 12/12 行偏离，并被打上全部 7 类缺陷标签
  （基数含护盾/溢出 ×5、减疗下限缺失 ×5、上限/窗口核算 ×6、免疫仍治疗 ×2、
  重复重折算 ×2、生命超上限 ×2、超额顺延 ×7），证明追踪矩阵对缺陷敏感。

## 5. 并发稳定与边界

- `go test ./... -race -count=1`（含全部新测试）全部通过；`-count=5`、`-race -count=2` 反复通过。
- `TestConcurrencyDuplicateStorm`：64 goroutine 同一事件并发上报，仅 1 次生效、63 次返回同一首结果，
  血量恰好 +20，`Events=1 Duplicates=63`。
- `TestConcurrencyMixedLoad`：4000 个严格有序事件 + 12 读/快照 goroutine + 4 帧推进 goroutine
  持续交错，无错误泄漏、无竞争、无死锁，不变量（血量界、`WindowApplied<=PerSecondCap`）成立。
- `verify/cmd/soak`：32 worker、15s 混合压测约 7.4 万次操作，`panics=0`、goroutine `1->1`、
  不变量通过（`artifacts/verification/soak-report.json`、`soak-samples.jsonl`）；
  另跑过 `go run -race` 的 8s 压测，无 race 报告。
- `verify/boundary_test.go`：零值配置（全 cap=0、WindowFrames=0）、`math.MaxInt` 生命/写入不溢出、
  `Shielded>Amount` 且 `LifeBefore<0` 基数归零、空免疫 ID 拒绝、空快照往返。

## 6. 复跑方式

```bash
# 沙箱内默认 GOCACHE 指向只读 HOME，需指定可写缓存（普通环境可省略）
export GOCACHE=/tmp/life-gocache GOPATH=/tmp/life-gopath

go test ./...                         # 15 个公开用例 + verify 验收 + 根目录步预算测试
go test ./... -race -count=1          # 竞争检测
bash scripts/run_verification.sh 15   # 一键全量：公开重复/race/步预算/预言机/50万/bench/复现/压测
go run ./verify/cmd/repro             # 生成 repro-trace.jsonl 与 repro-report.json
go run ./verify/cmd/soak -duration 15s -workers 32
go test ./verify/ -bench . -run '^$' -benchtime=1s
```

产物在 `artifacts/verification/`（各步骤日志 `logs/`、`repro-report.json`、`repro-trace.jsonl`、
`soak-report.json`、`soak-samples.jsonl`、bench 日志与 CPU profile、`pipeline-final.log`）。

## 7. 交付文件

- `lifesteal_conversion_warden.go`：完整实现（唯一生产代码改动）。
- `zz_lifesteal_step_trace_test.go`：目标一运行期步预算白盒计数。
- `verify/oracle.go`：独立预言机 + 可复现题面缺陷的朴素基线。
- `verify/acceptance_test.go`、`verify/large_accuracy_test.go`、`verify/boundary_test.go`、`verify/bench_test.go`。
- `verify/cmd/repro/main.go`、`verify/cmd/soak/main.go`：逐事件追踪/复现与并发压测 CLI。
- `scripts/run_verification.sh`：可重复的终端验证流水线。
