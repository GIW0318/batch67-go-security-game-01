# 勒索写入爆发门禁验证记录

## 实现范围

- `ransomware_write_burst_gate.go`：实现线程安全的进程画像、逻辑时间窗口、熵/改名/诱饵三条件判定、同临界区双冻结、原始副本预算与淘汰、整组回滚、误报释放、过期回收和可校验 JSON 快照。
- `tests/acceptance_contract_test.go`：新增三条件召回/缺项零误判、512 MiB 预算整组回滚、64 worker 并发、快照并发恢复、空值/重复/越界/乱序/损坏快照等验收测试。
- `acceptance/main.go`：真实临时文件、真实 `os.Rename`、真实 ZIP、回环 HTTP sink 和冻结 fence 的端到端实验台；同时运行千/万路并发压测并输出 JSON、pprof、trace。
- `scripts/run_verification.sh`：一键执行格式、Vet、官方测试、race、重复测试、trace/pprof、实验台重复和浸泡压测。
- `artifacts/verification/`：本次运行日志、JSON 报告、CPU/heap profile 和 trace。

## 复现命令

当前容器默认 Go 缓存目录只读，先将缓存指到 `/tmp`：

```bash
export GOCACHE=/tmp/codex-go-cache
export GOPATH=/tmp/codex-go-path

go test ./... -count=1 -v
go test ./... -race -count=10
bash scripts/run_verification.sh
```

精确 512 MiB 预算边界实验：

```bash
go run ./acceptance -cases 16 -workers 4 \
  -files 2 -payload-kib 262144 \
  -report /tmp/lab-512-report.json
```

## 验收结果

- 官方 `tests/test_ransomware_write_burst_gate_test.go`：15/15 通过。
- 新增验收测试：5/5 通过；完整套件共 20 个顶层测试。
- `go test ./... -count=50`：通过，日志见 `artifacts/verification/12-all-tests-repeat50.log`。
- `go test ./... -race -count=10`：通过，日志见 `artifacts/verification/13-all-tests-race-repeat10.log`。
- `go test ./... -shuffle=on -count=10`：通过，日志见 `artifacts/verification/14-shuffle-repeat10.log`。
- `GOMAXPROCS=1 go test ./... -race -count=3`：通过，日志见 `artifacts/verification/15-gomaxprocs1-race.log`。
- `bash scripts/run_verification.sh`：退出码 0；日志在 `artifacts/verification/01-vet.log` 至 `11-lab-soak.log`。
- 全部 race/重复日志未发现 `WARNING: DATA RACE`、`panic`、`deadlock` 或 `FAIL`。

## 目标一：判定召回与缺项误判

- 阈值组合覆盖 `(EntropyDeltaThreshold, RenameRateThreshold) = (1000,2)、(250,1)、(5000,5)、(1,12)`，并枚举三个信号阶段的 6 种顺序。
- `TestAcceptanceTripleRecallAndMissingItems` 实际生成 24 个三项同时成立进程：24/24 判定 `ransomware` 且写暂停、外联冻结同时为 true。
- 同测试生成 120 个缺项场景，覆盖仅熵、熵+改名、熵+诱饵、改名+诱饵、仅改名、仅诱饵：120/120 未判勒索、未暂停、未冻结外联。
- 真实实验台的朴素对照复现了题面误伤：仅按熵判定时，32/32 个正常压缩进程被暂停；仅按改名的启发式对“高熵+诱饵但改名数为 0”的形态漏报。

## 目标二：处置完整性与副本占用

真实文件+回环 HTTP 实验台 `artifacts/verification/lab-report.json` 的 13 项检查全部通过：

- 固定门禁场景使用 24 个真实文件，原始副本总量 `6,291,456` 字节；`RestoreBatch` 返回 24 份且逐份 SHA-256/字节一致，写入回滚目录后再次读盘校验，丢失 `0` 份。
- 备份仪表为 `6,291,456 <= 536,870,912`（512 MiB），淘汰 0、跳过 0。
- 触发后采样器记录 8,932 次状态采样，`Paused != EgressFrozen` 的不对称样本为 0。
- 冻结后发起 128 次真实 loopback HTTP POST：128 次全部被 fence/门禁阻断，0 次成功；sink 字节数在冻结前后均为 160。
- 朴素“只暂停写句柄、不冻结外联”对照中，loopback sink 在写暂停后仍收到 7,680 字节、8 个请求，直接复现了题面中的外联未断。
- `ConfirmFalsePositive` 在副本完整时同时清除 `Paused` 和 `EgressFrozen`，释放计数为 1。
- 精确边界报告 `artifacts/verification/lab-512mib-report.json`：2 个 256 MiB 文件合计 `536,870,912` 字节，备份占用恰好等于 512 MiB 上限，回滚 `lost_copies=0`。

## 并发、压测与追踪

- `artifacts/verification/lab-soak-report.json`：20,000 个三条件进程、64 worker、140,000 个事件；召回 20,000、整组恢复 20,000、确认释放 20,000、意外错误 0、双冻结不对称样本 0；压测耗时 175 ms，结束后 20,000 个已释放画像经超过两个窗口的过期扫描全部回收，`goroutines_after=2`。
- race 实验台报告 `artifacts/verification/lab-race-report.json`：300 路并发场景在 `-race` 下全部通过。
- 并发测试 trace：`artifacts/verification/gate-concurrent.trace`；同步阻塞与调度分析导出在 `gate-trace-sync-top.txt` 和 `gate-trace-sched-top.txt`。
- 实验台 CPU/heap profile：`lab-cpu.prof`、`lab-mem.prof`、`lab-soak-cpu.prof`、`lab-soak-mem.prof` 及对应 top 文本。

## 边界覆盖

已验证空进程/空路径/负 tick/未知操作/改名缺目标路径、空诱饵路径、重复诱饵、诱饵预算、nil 与空字节内容、单份副本超预算、最旧副本淘汰、窗口整点与乱序 tick、重复扩展名集合、删除后重建、未知进程、未暂停恢复、无副本确认、空/畸形/版本不符/损坏快照，以及快照恢复后暂停与诱饵状态保持。

门禁核心是进程内并发安全裁决与状态面；`acceptance/main.go` 中的文件操作、HTTP sink 和 `egressFence` 是参考执行桥，用于在真实 OS/网络调用上验证“裁决后写与外联同一状态边界生效”。生产接入时应让文件写入代理和网络发送代理同步调用 `RecordWrite`/`PauseState` 或等效 fence，确保被拒操作不接触真实句柄和 socket。
