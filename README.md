# batch67-go-safety-auth-11

模块路径：`gsb/batch67-go-safety-auth-11`
包名：`task`
实现文件：`ds2_challenge_flow.go`
用例目录：`tests/`

## 题面

高金额交易进入挑战后，两个实例同时完成同一笔挑战，两边都拿到了可兑付的认证值，事后对账才发现同一交易被兑付两次；把金额改大后拿旧认证值提交仍被接受，挑战尚未结束也会提前返回认证结果。单线程逐笔重放时这些错误几乎不出现，压测并发升到两百以上就稳定复现，收单方看到的认证结果与提交时的金额、币种对不上，日志里也分不清是挑战、绑定还是消费环节出的问题。

目标：必须在真实运行、并发压测与追踪中复现并定位，只读源码无法判断。目标一：从提交到产出认证值的判定延迟，验收阈值单笔 P99 不超过 20 毫秒；目标二：绑定不符、重复消费与未完成挑战三类请求的漏放错误率，验收阈值 10 万次混合请求 0 次漏放。同时必须保证并发在线稳定性（无崩溃、死锁、泄漏）与刁钻边界（空值、重复、越界、时序交错）不退化；必须使用终端工具链反复运行、采样、压测与追踪验证，只读源码无法判断。两者相互制约，压缩判定步骤会诱使提前发出认证值，放宽绑定核对则带来漏放，允许的权衡是把绑定核对合并进同一次原子提交并只遍历一次，但不得以牺牲任一目标为代价；验收必须同时满足两个阈值，并保证功能正确。

## 运行方式

```bash
go test ./...
```

## 并发与安全验收

一键执行格式检查、`go vet`、官方测试重复、全量测试、`-race`、256 协程风暴重复、10 万混合请求、200/256 worker 延迟采样、CPU/mutex/trace 和 20 秒浸泡：

```bash
bash scripts/run_ds2_validation.sh
```

可覆盖默认参数，例如：

```bash
RUN_DIR=artifacts/verification/fresh-manual \
OFFICIAL_COUNT=20 STORM_COUNT=20 LATENCY_REPEAT=5 SOAK_DURATION=20s \
bash scripts/run_ds2_validation.sh
```

也可以单独运行验收 CLI：

```bash
go test -race ./... -count=1
go test -race ./tests \
  -run 'TestDS2Concurrent(SameChallengeAndAuthStorm|BindingMismatchStorm)' \
  -count=20
go run ./cmd/ds2accept -mode=mixed -requests=100000 -workers=256 -seed=74277 \
  -artifact-dir /tmp/ds2-mixed -events /tmp/ds2-mixed-events.jsonl
go run ./cmd/ds2accept -mode=latency -workers=200 -latency-samples=500 \
  -artifact-dir /tmp/ds2-latency-200
```

## 根因与修复边界

- 双赢家来自“先检查 `Completed`，再分别发布挑战完成态和认证值”的非原子窗口；`CompleteChallenge` 在同一把互斥锁内完成关闭态、有效期、尝试次数、恒定时间答案校验、token 索引写入和状态迁移，因此同一挑战只有一个成功返回。
- 金额改大后旧认证值仍被接受，是因为消费前没有把认证值索引到的交易与提交请求的 `TransactionID`、`Amount`、`Currency`、`Acquirer` 一次性绑定核对；`Present` 只做一次 `byValue` 查找，并在同一临界区内完成绑定、过期、消费态检查和 `consumed` 迁移。
- 未完成挑战提前发证来自错误答案分支或状态判断绕过；错误/空答案只增加尝试次数并返回 `ErrWrongChallengeValue`，只有答案正确且挑战未过期、未耗尽时才产出认证值；过期或耗尽会终止交易并删除已发值。
- 并发重复兑付由 `StatusConsumed` 的原子翻转和 `ErrValueConsumed` 保证；256 个相同认证值并发 `Present` 时恰好一个接受，其余全部拒绝。
- 验收器把每次调用记录为带 `scenario/family/category/stage/expect_ok/ok/error/latency_us` 的 JSONL 事件，报告按 `challenge-closed`、`wrong-challenge-value`、`challenge-expired`、`binding-mismatch`、`value-consumed`、`no-auth-value` 等错误类型分类，可区分挑战、绑定和消费环节。

## 本次新鲜验证结果

证据目录：`artifacts/verification/fresh-20261209-045008/`，汇总见 `artifacts/verification/fresh-20261209-045008/SUMMARY.md`。

- 混合请求：种子 `42`、`74277`、`20261209` 各 100,000 次、256 worker，合计 300,000 次，漏放 0、意外错误 0、不变量审计干净、goroutine 增量 0。
- 签发延迟：200 worker/100,000 样本端到端 `SubmitTransaction -> RequestAuthentication -> ChallengeOf -> CompleteChallenge` 的 P99 为 `11.707ms`；256 worker/102,400 样本 P99 为 `15.079ms`；200 worker 五次重复 P99 为 `14.153–17.259ms`，均低于 `20ms`。
- 并发风暴：新增 `tests/ds2_storm_acceptance_test.go` 使用 256 协程同时完成同一挑战和消费同一认证值，并在 `-race -count=20` 下通过。
- 在线浸泡：256 worker、20 秒、3,134 批、15,670,000 次混合请求全部通过，无崩溃、死锁、审计错误或残留进程。
- 变异反证：对双赢家、重复消费、绑定绕过和提前发证四个缺陷副本各运行 100,000 次混合请求，验收器分别报告 1,000、5,000、1,000（另 1,000 审计异常）、1,000 次漏放并以非零状态退出；256 协程探针也直接观察到 256 个挑战赢家、256 个重复消费接受和绑定篡改被错误接受。
