# batch67-go-security-totp-window-ledger

- 模块路径：`gsb/batch67-go-security-totp-window-ledger`
- 包名：`task`
- 实现文件：`totp_window_ledger.go`
- 核心类型：`TOTPWindowLedger`
- 用例目录：`tests/`

## 机制

时间窗时钟与已用码账本共用同一份代际、同一份每用户码预算和同一个清理游标。用户按登记顺序编号，记录登记时的步号与代际；步号只能前进，推进时同时推进代际。校验要求用户已登记、码的位数与配置一致、步号不晚于当前步且落后不超过窗口偏移、该用户没有保留同一个码、用户保留的码数未超出预算。保留判定、验证记录与已用码写入必须同在一步完成，成功后写一条验证记录、一条已用码记录，已用码在保留窗内对该用户保持权威。

已用码按接收顺序保留，清理按预算逐轮扫过并从中断处继续，保留窗已耗尽的码被回收，未耗尽的码保持不变。退役用户会释放其全部已用码与用户名额，验证记录保留供查询。配置变更推进代际，已有用户、已用码与验证记录不被驱逐。

快照是不透明字节，恢复后用户、已用码、验证记录、每用户预算、当前步、代际与计数必须能继续推进；损坏、截断或空载荷整次拒绝且不改变现有账本。

## 两个目标

目标一：同一用户同一验证码的并发校验只允许成功一次，重复校验、窗口外校验与格式不合法校验必须被拒绝且不产生第二条验证记录；空标识、重复用户、未知用户、每用户码预算超限与非正码预算全部被拒绝且不改变现有账本；快照恢复后的当前步、已用码与验证进度一致。

目标二：已用码记录达到五万条时，单次校验判定的 p99 不高于两毫秒，每轮过期清理的 p99 不高于五毫秒，常驻内存不高于六十四兆，单次判定的候选比较不超过八次；每轮清理最多翻看六十四条已用码记录，记录继续增加也不得抬高单次开销；两个目标互相制约，不得为达成一个牺牲另一个。

## 对外方法

构造函数返回可用对象。`Config`、`Generation`、`CurrentStep`、`User`、`Users`、`UserCount`、`Verification`、`Verifications`、`UsedCode`、`UsedCodes`、`UsedCount`、`LastSweep`、`Stats` 只读当前状态；`Configure`、`AdvanceTo`、`RegisterUser`、`Verify`、`SetCodeLimit`、`Sweep`、`RetireUser`、`Snapshot`、`Restore` 在桩状态下返回未实现错误。

## 运行方式

```bash
cd "/mnt/d/CC-领域专项/工作区/batch67-go-3p/batch67-go-security-totp-window-ledger"
export GOCACHE=/home/admin/.cache/go-build-2p
gofmt -w .
go build ./...
go vet ./...
go test ./... -count=1 -v
```

桩状态下 15 条用例全部失败（15 FAIL / 0 PASS / 0 SKIP），实现完成后应全部通过。
