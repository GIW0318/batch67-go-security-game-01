# 验证入口：可信列表层级 batch67-go-safety-auth-13

完整结论与数据见 `artifacts/VERIFICATION_REPORT.md`，变异对照见 `artifacts/my-mutation-results.md`。

## 一键复跑（真实运行 / 采样 / 压测 / 追踪）

```bash
cd /home/admin/feedback/uid74279
export GOCACHE=/tmp/gocache-74279   # 本机默认 Go 缓存目录只读时需要
bash validation/run_verification.sh
```

脚本依次执行：`gofmt`/`go vet`/`go build` → `go test ./... -count=1`
→ `go test -race ./tests/... ./validation/contract/...` → 逐级回放
（`validation/replay`，26 项断言 + `artifacts/my-replay-trace.jsonl`）→
5 轮 10 万查询洪泛（`validation/flood`，每轮两波各 10 万，独立预言机）→
5000 条目 P99 采样（`validation/bench`，默认与 `GOMAXPROCS=1` 各一次）→
3s/12 worker 常规压测与 2s/8 worker `-race` 压测。日志：`artifacts/verification-run.log`。

## 单独运行

```bash
go test ./... -count=1
go test -race ./... -count=1
go run ./validation/replay
go run ./validation/flood -seed 20261209
go run ./validation/bench
go run ./validation/stress -duration=3s -workers=12
go test ./validation/bench -run='^$' -bench=. -benchtime=1s
```

## 最终阈值结果（终验门禁复跑 2026-12-09 05:13 CST，日志 `artifacts/verification-run.log`）

- 5000 条目完整 `Resolve` P99：**2.342 ms**（默认 16 线程，2001 样本）/ **2.974 ms**（`GOMAXPROCS=1`），阈值 5 ms；同代码固化轮曾测得 2.053 / 2.935 ms，多轮波动均有 ≥1.7× 余量，单次 max 最差 4.86 ms。
- 10 万服务查询误放：**0**。本次门禁脚本连跑 5 轮（种子 20261210–20261214），每轮两波各 10 万、合计 **100 万查询**，误放/漏放均为 0；另有评分式探针 `TestFlood100000QueriesZeroMisplacement` 双跑与 `-race` 通过。
- 官方 15 用例（`-count=5` 稳定）与 9 个边界契约用例（`-count=2`）全绿，`-race` 无竞争；回放 16 步 / 26 断言全过。
- 压测 3s×12 worker：130,012 查询 / 24,632 解析 / 6,622 快照 / 3,125 恢复 / 2,144 预期版本回滚，`unexpected=0 panics=0 deadlocked=false goroutines_after=1`；`-race` 2s×8 worker（23,563 查询 / 4,432 解析）同样干净。
