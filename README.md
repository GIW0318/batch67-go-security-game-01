# batch67-go-safety-auth-01

模块路径：`gsb/batch67-go-safety-auth-01`
包名：`task`
实现文件：`srp_verifier_exchange.go`
用例目录：`tests/`

## 题面

口令验证器交换在真实登录流量里出现两端会话密钥对不上，客户端与服务端各自算出的结果时同时对错；账号重新登记后旧凭据仍能完成握手，失败尝试次数在账号记录与统计之间也对不上。低并发手工重放完全正常，只有把并发登录、重新登记与掉线重试交替压上去才零星复现，日志里看不出是公开值校验、转录证明还是尝试预算先失效。

目标：必须在真实运行、采样与压测中复现并定位，只读源码无法判断。目标一：认证准确率，验收阈值 5 万次混合登录中会话密钥不一致数为 0、旧代际受理数为 0、正确口令误拒数为 0；目标二：握手延迟，验收阈值单次握手 p99 不超过 50 毫秒、单账号每分钟握手不超过 120 次、常驻内存不超过 256MB。同时必须保证并发在线稳定性（无崩溃、死锁、泄漏）与刁钻边界（空值、重复、越界、时序交错）不退化；必须使用终端工具链反复运行、采样、压测与追踪验证，只读源码无法判断。两者相互制约，允许在群参数强度、尝试预算与并发会话数之间按配置取舍，但不得以降低群参数强度或放宽失败预算换取延迟；验收必须同时满足两个阈值，并保证功能正确。

## 运行方式

```bash
go test ./...
```

## 验收复现

```bash
bash scripts/run_acceptance.sh
```

脚本会依次执行普通测试、`-count=20` 重复测试、`-race` 测试，构建压测器并运行 50,000 次混合登录：500 个账号、96 个 worker、每账号 120 次/分钟 pacing、RFC 3526 2048 位群。

最终 JSON 判定写入 `artifacts/load-50000-acceptance.json`，CPU/heap profile 与 trace 写入 `artifacts/`。验收要求 `mismatchKeys`、`staleAccepted`、`falseReject`、`unexpected`、`panics` 均为 0，且 p99 ≤ 50ms、单账号 60 秒滑动窗口 ≤ 120、RSS ≤ 256MB。

需要隔离 Go 缓存时可使用：

```bash
GOCACHE=/tmp/gsb-gocache GOPATH=/tmp/gsb-gopath bash scripts/run_acceptance.sh
```
