# 并发 OTP 计数器验收记录

## 修复核心

- OTP 使用 `<PublicID>.<Base64URL(nonce || AES-GCM 密文)>` 信封；每次 `Verify` 只调用一次 `cipher.AEAD.Open`，令牌的 AEAD 在注册/重注册时缓存。
- 每个令牌有独立 `sync.Mutex`。`Verify` 在同一临界区内完成解密后的身份校验、`Counter <= HighWater` 判定、窗口/日限额检查和高水位推进，避免 check-then-act 竞态。
- 严格要求新计数器大于高水位：精确旧口令重放计为 duplicate；同一计数器但语义负载不同（例如更换 `SessionCounter`）或超出 `ResyncWindow` 的明显回退按克隆证据冻结；向前越窗标记 `ResyncRequired`。
- 映射表用 `sync.RWMutex` 保护；`Stats`、`Token`、`Snapshot` 只取状态指针或拷贝，不与令牌锁形成反向锁序。快照包含高水位、最近负载、冻结/重同步和统计，恢复后旧 OTP 仍被拒绝。

## 一键复跑

```bash
bash scripts/run_acceptance.sh
```

脚本会执行格式化、`go vet`、全量测试、20 轮目标重复、`-race`、10 万混合测试、20 万基准、Go execution trace、CPU/mutex/memory profile，以及端到端 CLI 和负面对照。

单独复现“拆分检查与推进”的竞态对照：

```bash
bash scripts/reproduce_race.sh artifacts/validation/repro-manual
```

## 最终结果（最终代码复跑目录 `artifacts/validation/run-20261209-035250`）

同一会话中另做了独立复跑：`artifacts/validation/resume-20261209-034850`（CLI 全阶段 + 10 万 trace 独立审计）、`artifacts/validation/resume-repro-20261209-034930`（负面对照）、`artifacts/validation/resume-race-cli-20261209-035017`（Race CLI 10 万混合）。各轮数值有正常调度波动，结论一致。

- `go test ./... -count=1`：20 个测试函数全部通过；`go test -race ./... -count=1` 通过。
- 10 万次混合提交（32 worker，含精确重放、同计数换会话、远近回退、前向越窗、空值、畸形、未知公钥、篡改密文和新鲜序列）：攻击提交误接受 `0`，panic `0`，非预期错误 `0`；接受计数器无重复且最终高水位等于最大已接受计数。
- 10 万次同一 OTP 的 32 worker 压力：恰好 `1` 次接受，其余全部为 `ErrOtpRejected`/`ErrTokenFrozen` 路径，无崩溃。
- 单令牌 20 万条预生成唯一 OTP 的纯核验 CLI：本轮 `2,797,379 ops/s`（71.495 ms），历史轮次最高 `2,963,430 ops/s`；Go 基准三轮 `396.3 / 383.0 / 377.0 ns/op`（约 `2.5–2.7M ops/s`，`216 B/op`、5 allocs/op）；解密计数 `200000/200000 = 1.000 decrypt/verify`，满足 `20000 ops/s` 且解密操作数不超过 1 的阈值。
- Race 检测器下的端到端 CLI（5 万吞吐 + 10 万混合 + 10 万同口令压力）：吞吐约 `194,971 ops/s`（Race 插桩开销），10 万混合仍为 `attack_false_accepts=0`，10 万同口令压力仍只有 `1` 次接受、`goroutines_after=2`。
- 负面对照（故意把读取高水位、让出调度、写回高水位拆成非原子步骤）：本轮 20 轮全部出现多个接受，共 `905` 次接受（每轮应只有 1 次；历史轮次为 18/20 轮、712 次或 20/20 轮、769 次）；`go run -race` 报告 `WARNING: DATA RACE`，定位在拆分后的计数器读写。生产实现的同口令并发测试始终只有 1 次成功。
- Trace 独立审计（`replay-trace.jsonl`，10 万行、`seq` 唯一）：全部 449/353 等接受事件均为 `kind=fresh-sequential, attack=false`，九类攻击载荷（精确重放、同计数换会话、远近回退、前向越窗、空值、畸形、未知公钥、篡改密文）的误接受数为 0。

## 关键证据

- 汇总报告：`artifacts/validation/run-20261209-035250/acceptance-report.json`（稳定副本 `artifacts/validation/acceptance-latest.json`）
- Race CLI 报告：`artifacts/validation/run-20261209-035250/race-cli-report.json`
- 基准输出：`artifacts/validation/run-20261209-035250/bench-throughput.txt`
- 10 万混合 JSONL 追踪：`artifacts/validation/run-20261209-035250/replay-trace.jsonl`（稳定副本 `artifacts/validation/replay-trace-latest.jsonl`）
- Go trace 与同步阻塞 profile：`artifacts/validation/run-20261209-035250/otp-concurrency.trace`、`artifacts/validation/run-20261209-035250/trace-sync-top.txt`
- CPU/mutex/memory 采样：`artifacts/validation/run-20261209-035250/cpu-top.txt`、`artifacts/validation/run-20261209-035250/mutex-top.txt`、`artifacts/validation/run-20261209-035250/mem-top.txt`
- 负面对照日志：`artifacts/validation/run-20261209-035250/repro/naive-check-then-act.log`、`artifacts/validation/run-20261209-035250/repro/naive-race.log`

本地环境的默认 Go 缓存目录只读，因此脚本默认使用 `GOCACHE=/tmp/feedback-go-build`；在普通环境中可覆盖为任意可写缓存目录。
