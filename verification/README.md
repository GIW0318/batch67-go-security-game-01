# Fast Open Cookie Gate 运行时验收

本目录包含两类可执行验证资产：

- `naive/main.go`：题面四类缺陷的朴素模型。它故意不绑定地址、不检查代际/吊销、失败不清缓存，用于在真实进程中复现攻击链。
- `../acceptance/main.go`：针对正式 `task.TcpFastopenCookieGate` 的验收程序，输出 JSON 报告，并可同时生成 CPU、heap、mutex profile 和 Go execution trace。

## 一键运行

```bash
bash scripts/run_fastopen_validation.sh
```

脚本会依次执行：

1. `gofmt` 与 `go vet`
2. 仓库原有 15 个契约测试和新增并发/边界测试
3. `go test -race ./...`
4. 普通测试重复 20 轮
5. 朴素缺陷模型复现
6. `N=100000`、16 路正式验收
7. race 构建下的正式验收
8. 4 组 benchmark 与 pprof/trace 采样
9. trace 的 sync/sched profile 解析

产物写入 `artifacts/validation/<timestamp>/`，`artifacts/validation/latest` 指向最近一次运行；固定最终运行位于 `artifacts/validation/final/`。

在当前沙箱中，Go 默认缓存目录可能只读；脚本默认使用：

```bash
GOCACHE=/tmp/gsb-fastopen-go-cache GOPATH=/tmp/gsb-fastopen-gopath bash scripts/run_fastopen_validation.sh
```

也可以自定义负载：

```bash
N=500000 LANES=64 bash scripts/run_fastopen_validation.sh
```

## 单独运行

```bash
# 复现朴素模型的 5 个失败现象
go run ./verification/naive

# 目标一 + 目标二 + 并发/边界验收
go run ./acceptance \
  -n 100000 -lanes 16 \
  -report /tmp/fastopen-report.json \
  -cpuprofile /tmp/fastopen-cpu.prof \
  -memprofile /tmp/fastopen-mem.prof \
  -mutexprofile /tmp/fastopen-mutex.prof \
  -trace /tmp/fastopen.trace

# 并发竞争回归
go test -race ./tests -run 'TestRuntime' -count=1 -v

# 凭据首包吞吐采样
go test ./tests -run '^$' -bench 'BenchmarkAccept' -benchtime=200000x -benchmem
```

## 阈值映射

- 握手完成前应用可读字节：验收程序的 `app_readable_bytes_before_handshake` 必须为 `0`。
- 每条连接交付次数：`delivery_operations` 与 `application_ledger_calls` 必须等于成功会话数；第二次 `HandshakeComplete` 必须返回 `ErrConnClosed` 且不再返回数据。
- 失败连接遗留：`failed_connection_leftover_bytes` 和每次 `PendingEarlyData` 必须为 `0`；下一条连接只能收到自己的新负载。
- 吞吐：三类携带凭据首包（有效、地址不符、代际过期）分别统计 ops/s，且并行混合负载也必须达到 `50000` ops/s。
- 回退正确性：`address_mismatch_fallback_rate` 与 `generation_expired_fallback_rate` 必须为 `1`，裁决必须是 `Fallback=true` 且对应 reason。
- 在线稳定性：64 路生命周期波次、同连接 Complete/Failed 竞争、旋转/签发/吊销交错均不得出现意外错误；结束时 `UnackedBytes=0`，race detector 无报告。

最近一次 `artifacts/validation/final/acceptance-report.json` 的实测结果为：700 次目标一交付操作全部唯一且正确，握手前可读 0 字节、失败遗留 0 字节；顺序三类最低约 `2.84M ops/s`，16 路混合约 `3.71M ops/s`；race 构建下最低类仍约 `438k ops/s`。`artifacts/validation/stress/acceptance-500k-64lanes.json` 记录了 50 万/类、64 路加大压测，混合约 `3.57M ops/s`，错误数为 0。
