# batch67-go-safety-auth-22

- 模块路径：gsb/batch67-go-safety-auth-22
- 包名：task
- 实现文件：par_request_uri_gate.go
- 用例目录：tests/
- 核心类型：ParRequestURIGate

## 题面

推入式授权请求上线后出现同一地址被两个客户端先后取用都获放行，同一地址在有效期内重复消费仍能再换一次；请求对象只改一个字节，摘要校验照旧通过，为受众甲与资源乙签发的地址在丙处也被接受；客户端不符或摘要不符的尝试还把地址烧掉，同一客户端重复推送同一对象却新建出多条地址。低并发单次推送看不出问题，只有把并发推送、重复消费、时钟回拨与快照恢复交替压上去才零星复现，日志里分不清是客户端绑定、摘要比对还是过期判定先失效，恢复失败后还会留下半套状态。

目标：必须在真实运行、采样与压测中复现并定位，只读源码无法判断。目标一：一次性消费与绑定准确率，验收阈值 128 路并发消费同一地址时成功数恰好为 1、非归属客户端消费成功数为 0、请求对象摘要或受众被篡改的尝试放行数为 0、60 秒过期边界误放行数为 0；目标二：推入表上限与消费延迟，验收阈值表上限 4096 条超过即拒绝、消费 p99 不超过 5 毫秒、快照恢复失败后的状态差异数为 0。同时必须保证并发在线稳定性（无崩溃、死锁、泄漏）与刁钻边界（空值、重复推送、越界、时序交错、时钟回拨）不退化；必须使用终端工具链反复运行、采样、压测与追踪验证，只读源码无法判断。两者相互制约，允许在幂等复用、摘要缓存与表清理之间取舍，但不得以放宽一次性或绑定校验换取吞吐；验收必须同时满足两个阈值，并保证功能正确。

## 运行方式

```bash
go test ./...
```

## 并发与验收压测

仓库附带零外部依赖的验收压测命令，覆盖 128 路单胜、四类绑定篡改、60 秒边界、时钟回拨、4096 表上限、幂等复用、p99 延迟、快照原子恢复和混沌交错：

```bash
go run ./cmd/parstress -out artifacts/par-stress-report.json
```

需要竞态检测时可运行：

```bash
go test -race ./... -count=2
go build -race -o /tmp/parstress-race ./cmd/parstress
/tmp/parstress-race -winner-rounds 4 -binding-rounds 1 -expiry-rounds 1 \
  -latency-samples 256 -chaos-duration 750ms
```

本轮归档的运行日志、变异复现、10 次重复压测汇总和 profile/trace 导出位于 `artifacts/verification/`。当前沙箱默认 Go 缓存目录只读时，可额外设置 `GOCACHE=/tmp/par-go-cache GOPATH=/tmp/par-go-path GOTMPDIR=/tmp`。
