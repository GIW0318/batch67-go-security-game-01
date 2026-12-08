# batch67-go-game-av-07 — 模式切换/冗余/遮盖 修复与终端验证

## 问题定位（真实运行/采样/压测，而非只读源码）

仓库根实现 `codec_mode_redundancy.go` 原本是全桩（所有方法返回 `errNotImplemented`），
公开用例 16/16 失败。按题面三类故障域，用 `cmd/avverify` 里的**缺陷基线模型**在同一条
“语音/音乐交界剧烈振荡”的 600 帧流（20 ms/帧，交界区每 1–3 帧翻转一次原始判据）上复现了症状：

- **决策窗口缺失**：朴素“逐帧 argmax、无窗口/锁定/速率帽”编码器产生 **97 次切换**，
  最忙 1 秒 **28 次**翻转（对应“一秒内来回改判多次”）。
- **冗余副本未丢弃**：朴素解码器把切换帧载荷前缀（复制的旧模式尾样）原样输出，
  切换点累计 **582 个重复样本**（对应“切换点附近一小段重复样本”）。
- **遮盖计数/模式标识复位缺失**：粘性解码器对丢失无限遮盖、且晚到的 Music 模式 ID
  后仍停在 Speech（对应“模式标识帧弱网丢失后无限期沿用旧模式、新标识迟迟不复位”）。

同一度量谓词作用于真实实现时全部为 0/达标；三类变异（关闭速率帽、不剥离冗余、
模式 ID 不采纳）分别被新增验收测试与公开用例捕获（日志 `artifacts/av_mutation_A.log`、
`artifacts/av_mutation_BC.log`），证明验收检查不是空转。

## 实现要点（`codec_mode_redundancy.go`）

- **滑动观察窗投票**：保留最近 `WindowFrames` 个特征，满窗后按 Speech/Music 总分
  严格多数裁决；平局保持当前模式（消除边界抖动）。时间线与公开用例精确对齐
  （W=2 时第 3 帧切换、W=4 时第 6 帧首次切换、第 9 帧 capped-defer、第 10 帧落地）。
- **锁定**：切换后 `LockFrames` 个后续帧禁止新切换；`LockRemaining()` 与公开断言一致
  （第 3 帧切换、L=4，观察到第 5 帧返回 2）。
- **每窗切换帽（滑动速率窗）**：只统计 trailing `WindowFrames` 跨度内的已提交切换，
  `SwitchesPerWindow=1` 时相邻切换序数间距 ≥ W，因此**任意固定/滑动 W 帧窗内 ≤1 次**，
  锁定期内 0 次。被帽拦截的请求返回 `Deferred=true` 并在后续帧重新裁决，下一决策槽落地
  （规范时间线 9→10，延迟 1 = L+1，L=0）。
- **冗余与样本连续性**：切换计划携带 `Tail[:RedundancyBytes]` 独立副本，`SwitchPoint=len`；
  `Decode` 对切换帧剥离 `Payload[:SwitchPoint]`，输出 `Payload[SwitchPoint:]` 并置
  `RedundancyDropped`。无损对抗流上解码器输出与“每帧新样本”规范流**逐字节相等**，
  切换点重复样本 = 0。
- **弱网恢复**：丢失帧使连续丢失计数 +1；`<=ConcealLimit` 时回放上次解码样本（Concealed），
  超过则输出等长零样本（Silenced），不再无限遮盖；任何 `HasModeID` 包立即采纳模式、
  清零丢失 streak 并返回 `Reset=true`（若此前有丢失则 `Recovered=true`）。
- **边界与原子快照**：配置/特征/包全量校验（`ErrInvalidConfig/Feature/Packet`），
  重复/乱序 FrameID 返回 `ErrFrameOrder` 且不推进状态；快照为带 magic/版本/CRC32 的
  二进制 blob，Restore 先完整解析+校验配置一致再整体替换，坏 blob 返回 `ErrBadSnapshot`
  且原状态不变；快照有界（20 万帧后仅 367 字节，窗口与切换历史均滚动裁剪）。
- **并发**：单一 `sync.Mutex` 串行化全部状态机；返回切片均为独立拷贝；codec 自身不启 goroutine。

## 运行方式

```bash
# 沙箱默认 GOCACHE 只读时需重定向到 /tmp（本机已验证）
export GOCACHE=/tmp/gocache-uid74363 GOPATH=/tmp/gopath-uid74363

go test ./...                      # 15 个公开用例 + 11 个新增验收/并发用例 + 3 个 benchmark
go test -race ./... -count=1       # 竞态检测
./verify.sh                        # 一键：gofmt/vet/test/race/harness/bench，日志入 artifacts/

go run ./cmd/avverify -mode all \
  -trace artifacts/av_trace.out \
  -report artifacts/av_verify_report.log
# 可选 -mode repro|accept|weak|stress|mem|sensitivity，-seed，-workers，-events
```

## 验收结果（实测，证据在 `artifacts/`）

- `go test ./... -count=5`：根包与 `tests` 包均 ok；`go test -race ./... -count=2`：均 ok，无 DATA RACE
  （`artifacts/av_repeat_tests.log`）。
- `cmd/avverify -mode all`：**100 checks, 0 failures**，退出码 0（`artifacts/av_verify_stdout.log`、
  `artifacts/av_verify_report.log`）；race 版 `-mode all`：98 checks 0 failures
  （`artifacts/av_race_all.log`）；5 个种子 × all 与 6 个模式单独运行全部退出 0
  （`artifacts/av_repeat_harness.log`）。
- 目标一（严格画像 W=5/L=3/C=1，600 帧对抗流，种子 20261209）：37 次切换，
  任意固定 W=5 桶最大切换数 **1**，滑动 W 跨度最大 **1**，锁定期违规 **0**；
  600 个 JSONL 事件的 awk/jq 复核一致（`artifacts/av_event_analysis.txt`、`artifacts/av_events.jsonl`）。
- 目标二：无损流 2400 字节解码输出 == 2400 字节规范流，切换点重复样本 **0**，
  37 个切换帧全部 `RedundancyDropped` 且同帧生效（模式矛盾 0）；
  延迟场景 A 帽延迟 1 帧 ≤ L+1=1，场景 B 锁内决策 2 帧落地 ≤ L+1=4，场景 C 全部同帧生效。
- 弱网：脚本化“切换模式 ID 帧丢失→2 次遮盖→超限静音→晚到 Music ID 同帧 Reset”通过；
  随机弱网（80 丢包）最大连续遮盖 2 = `ConcealLimit`，22 个模式 ID 包全部同帧采纳、0 矛盾
  （`artifacts/av_events_weak.jsonl`）。
- 并发压测：16–24 worker × 300–400 生命周期 + 快照/Restore 风暴 + 5000 帧流式读，
  无错误/死锁，goroutine 数前后持平（无泄漏）；`-race` 下同样通过。
- 长运行：200,000 帧约 9 ms 级（基准 Observe ~34 ns/op、Decode ~27 ns/op、
  Snapshot+Restore ~520 ns/op，`artifacts/av_bench.log`），快照 367 字节且恢复后
  续跑 500 帧计划与活实例逐字段一致。
- 追踪：`runtime/trace` 产物 `artifacts/av_trace.out` 经 `go tool trace` 成功加载/拆分；
  语义级事件追踪为 `artifacts/av_events*.jsonl`。

## 新增/修改文件

- `codec_mode_redundancy.go`：完整实现（API 与错误哨兵保持不变）。
- `av07_acceptance_test.go`、`av07_concurrent_test.go`、`av07_rng_helper_test.go`、
  `av07_bench_test.go`：根包验收阈值、并发/泄漏与性能采样。
- `cmd/avverify/`：终端验收 harness（事故复现基线、阈值门禁、弱网、压测、长运行、trace/JSONL）。
- `verify.sh`、`VERIFICATION.md`、`artifacts/av_*`：复现脚本与运行证据。
