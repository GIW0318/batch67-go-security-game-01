# SAE 提交交换安全修复 — 真实运行验收报告

- 任务：`batch67-go-safety-net-01`（模块 `gsb/batch67-go-safety-net-01`，包 `task`）
- 主题：同一对等方 SAE 关联在对端重启 / 时间窗切换 / 并发重连附近的提交顶替、退化群元素、跨地址令牌、弱群提议与确认卡死
- 环境：`go version go1.23.4 linux/amd64`；CPU AMD Ryzen 7 9700X（8 核 16 线程，`nproc=16`）；内核 `6.18.58.1-microsoft-standard-WSL2`
- 日期：2026-12-09（Asia/Shanghai）
- 一键复现：`bash validation/run_validation.sh`（缓存/二进制/日志全部落在 `.runtime/`，已被 `.gitignore` 忽略）

## 结论

两个硬性阈值在同一套实现上**同时满足**，官方 15 个用例与新增 16 个边界契约用例在普通模式、`-race` 与重复计数下全部通过：

| 验收项 | 阈值 | 实测（固化运行 `validation/runs/latest-acceptance.json`） | 结论 |
| --- | --- | --- | --- |
| 单时间窗群元素运算 | ≤ 32 次 | 冷窗遍历全部 22 个编码残基 = **21 次**；30 窗采样每窗峰值 = **10 次**；20,000 次关联总计仅 **10 次** | 达标 |
| 关联吞吐基线 | ≥ 既定基线（ harness 默认 1,000/s） | 串行 **396,692 assoc/s**（20,000 次 / 50.4 ms）；32 worker 并发 **346,353 assoc/s**；benchmark 2,871 ns/op | 远超基线 |
| 10 万混合请求误接受 | 0 例 | `total=100000 dropped=100000 misaccepted=0 wrong_kind=0`，拒绝率 **100%**，六类攻击各自命中预期哨兵 | 达标 |
| 并发在线稳定性 | 无崩溃/死锁/泄漏 | 200×16 单胜者、100×16 顶替竞争、8k/32k 混合、32k 翻窗、640 次重连循环：`panics=0 other_errors=0`；`-race` 无 `DATA RACE`；goroutine 3→3 | 达标 |

安全结论在最终代码上重复验证：验收脚本固化 2 次全量 + 额外 5 次 10 万流重复 + 1 次 64 worker / 32k 交错重压 + 1 次手动全量，**每次都是 0 误接受、`ACCEPTANCE_PASS`**；另有 `-race` 插桩 2 万混合采样同样 0 误接受、无竞争。

## 源码现状与定位方法

仓库初始的 `sae_commit_exchange.go` 是 189 行纯桩：所有方法直接 `return SaeCommit{}, errNotImplemented`，官方测试全部失败（已在 GOCACHE 重定向后留存基线输出）。题面描述的三类偶发现象在桩代码上无法“复现缺陷”，因为安全语义整体缺失。按题面要求，本轮工作以**真实运行的压测/采样/追踪**驱动实现与定位，而不是只读源码：

1. 先用官方测试固定对外契约（状态串、错误哨兵、令牌 32 hex、窗口整除 `now/TokenWindow`、快照恢复已消费令牌等）。
2. 实现后用 `validation/sae_acceptance/main.go` 把题面三类症状编码成可计数的攻击流与并发相位，在真实二进制上反复运行。
3. 首次全量压测暴露一个**可定位的性能缺陷**：200 关联冒烟时串行 62k/s，而 20,000 关联全量只有 2,780/s。CPU profile（`.runtime/sae-cpu.prof`，20.54 s 采样）显示 `(*SaeCommitExchange).pendingCountLocked` 累计占 **77.86%**、`runtime.mapiternext` 占 43.05%——每次状态迁移都全量扫描 `peers` 计算 Pending，形成 O(n²)。改为维护增量 `pendingGauge` 后，同口径回到 **396,692/s（约 143×）**，profile 中只剩 mutex/hash/map 的常规开销（`.runtime/bench-cpu2.prof`）。

这一过程也明确了题面三选一的落点：**令牌核销、提交记录、确认推进三者必须在同一把锁内做成原子且有序的不变量**；任何一层先于另一层放行（先记后验、先核销后比对源、确认不覆盖提交）都会复现题面现象。

## 修复设计与症状映射

全部状态由单一 `sync.Mutex` 串行化，导出方法均为指针接收者、无内部 goroutine。状态机：

```
(无) --ReceiveCommit OK--> commit_received
commit_received --IssueAntiCloggingToken OK--> token_issued
token_issued   --AcceptCommit OK--> commit_accepted
commit_accepted  --ExchangeConfirm(正确)--> associated
commit_accepted  --ExchangeConfirm(错误)--> closed（清 Key/Confirm，失败计数+1）
associated/closed --Disconnect--> closed（清 Key；重复 Disconnect 幂等）
closed --ReceiveCommit（对端重启/重连）--> commit_received（保留跨会话失败历史）
```

| 题面症状 / 攻击 | 根因层 | 实现中的闭合机制（`sae_commit_exchange.go`） |
| --- | --- | --- |
| 先到提交被后到同址提交顶替 | 提交记录 | 活跃会话内首个有效提交被钉住：同 group+element 的重复帧幂等返回；不同帧返回 `ErrCommitConflict`，**绝不覆盖**；只有 `closed` 终态后才允许重启开新会话 |
| 退化群元素（单位元 `1`、`0`、越界、非子群残基）仍拿令牌并推进 | 提交记录 + 元素校验 | `ReceiveCommit` 在写记录前完成：十进制严格解析、`1 ≤ e < P`、显式拒绝 `e==1`、子群判定 `e^Q ≡ 1 (mod P)`（grp23：P=23,Q=11,G=2，合法非单位元仅 `{2,3,4,6,8,9,12,13,16,18}`）。非法即 `ErrBadElement`，不建 peer、不计数 |
| 弱群提议被接受 | 群策略 | `WeakGroups` 先于允许集合判定，弱群一律 `ErrWeakGroup`（即使同时在 Groups 中，黑名单优先）；未知群 `ErrUnknownGroup`；空群名落入未知 |
| 拿另一个源地址的令牌换到计算机会 | 令牌核销 | 令牌为 `crypto/rand` 128 bit → 32 小写 hex；内部记录绑定 `Peer + Window + commit 指纹(group\\0element)`。`AcceptCommit` 先查令牌值，再比 `tok.Peer==peer` → 不符 `ErrTokenMismatch`，**不标记消费、不改攻击者状态、不影响属主令牌**（契约测试连续 50 次跨源后属主仍可兑换） |
| 令牌重放 / 并发双花 | 令牌核销 | 所有谓词（源→已消费→窗口→提交绑定→状态）通过后才在锁内置 `Consumed=true` 并派生密钥；16 协程屏障同令牌严格 `1 成功 + 15 ErrTokenReused`；快照恢复后已消费令牌仍报 `ErrTokenReused` |
| 时间窗切换偶发 | 令牌核销 + 时钟 | 窗口 `now/TokenWindow`（负时钟向下取整）；令牌严格绑定签发窗口，跨窗 `ErrTokenExpired` 且状态停在 `token_issued`；已消费令牌跨窗优先报 `ErrTokenReused`；`SetNow` 加锁，翻窗压测与 `-race` 无竞争 |
| 弱/错确认后双方卡死 | 确认推进 | Confirm 为域分离 SHA-256，覆盖 `peer|group|element|key`；`crypto/subtle` 常量时间比较；错误确认立即 `closed` 并丢弃 Key（`Key()` 立即为 false）；正确确认才转 `associated` 且 `Associations` 只计一次 |
| 暴力猜确认 / 失败预算 | 确认推进 | 每 peer 失败计数跨重连保留；达到 `MaxFailures` 置 `Blocked`，后续 Receive/Issue 返回 `ErrFailureBudget`，`ResetFailures` 清计数且不动关联状态；未知 peer 复位返回 `ErrPeerNotFound` |
| 快照损坏导致状态被污染 | 持久化 | `Snapshot` 版本化 JSON（peer/token/窗口计数/元素缓存/时钟/计数，深拷贝）；`Restore` 先完整反序列化与校验、**成功后才加锁整体替换**；`{`、`{}`、未知版本等均返回包装 `ErrBadSnapshot` 且当前状态不变 |
| 预算与内存边界 | 全局 | `MaxTokensPerWindow`（按窗全局计数，滚动后恢复）、`MaxPendingCommits`（增量 gauge，终态释放槽位）、`MaxGroupOps`（按窗真实模幂计数）、`MaxFailures`、peer 地址长度/控制字符校验 |

### 目标一的成本权衡（不牺牲安全性）

- 唯一的“群元素运算”是子群 membership 模幂 `big.Int.Exp(e,Q,P)`，每次**不同残基**至多一次；结论按 `groupID + 规范残基` 缓存，重复提交/并发重连命中缓存为 0 次运算。
- 令牌用随机数而非群运算签发（符合“先发令牌、昂贵运算后置/摊销”的权衡方向）；Key/Confirm 是 SHA-256 KDF，不计群运算；`AcceptCommit` 只复用 Receive 已得到的校验结论。
- 预算按时间窗独立计数并在模幂前检查 `MaxGroupOps`；待处理提交数用增量 gauge 维护，热路径 O(1)。
- 数学上界：grp23 在 `[1,22]` 内共 22 个残基，单位元 `1` 廉价拒绝，其余 21 个各需一次模幂 → 单冷窗 ≤ **21 < 32**；任意温窗采样峰值 10。

## 目标二：10 万混合请求拒绝准确率

攻击流由固定种子 `20261209` 洗牌，六类配额合计 100,000；每类攻击都用真实流程构造到“恰好命中目标校验”的程度（跨地址令牌是属主真实签发的令牌；重放令牌是已成功兑换过的；过期令牌靠逻辑时钟跨窗；顶替针对已钉住的 200 个池 peer）。以固化运行 `validation/runs/latest-acceptance.json` 为准：

| 类别 | 配额 | 构造要点 | 命中哨兵（`error_kinds` 汇总） | 拒绝数 |
| --- | ---: | --- | --- | ---: |
| 非法元素 `bad_element` | 25,000 | 空串/空白/`0`/单位元`1`/越界`23,24,100`/负数/`+2`/非数字/带空格/`0x2`/超大整数/11 个非子群残基 | `bad_element` | 25,000 |
| 非法群 `bad_group` | 10,000 | `legacy-modp` 弱群 5,000；`grp99`/空/大小写不符/伪造群 5,000 | `weak_group` 5,000 + `unknown_group` 5,000 | 10,000 |
| 跨地址令牌 `cross_token` | 25,000 | 属主 `cross-owner` 真实令牌；固定攻击者 `cross-attacker` 与每 9 次一个全新攻击者 | `token_mismatch` | 25,000 |
| 令牌重放 `reused_token` | 15,000 | 令牌先正常兑换（消费）后反复提交 | `token_reused` | 15,000 |
| 过期窗口 `expired_token` | 10,000 | 每例窗口 `w` 签发、时钟前进 4 窗后兑换（独立节点） | `token_expired` | 10,000 |
| 同址提交顶替 `commit_replacement` | 15,000 | 对 200 个已钉住元素 `2` 的池 peer 交替发退化/越界/非子群帧与不同合法帧 `4/18` | `bad_element` 9,000 + `commit_conflict` 6,000 | 15,000 |
| **合计** | **100,000** | 洗牌混合 |  | **100,000（100%）** |

独立对照（证明拒绝逻辑没有误伤合法路径、也没有破坏提交钉住）：

- 跨源攻击结束后，属主令牌仍成功兑换并完成确认：`control_cross_owner_redeemed=1`。
- 200 个顶替池 peer 的原始提交全部仍是元素 `2`，并全部完成关联：`replacement_originals_completed=200/200`。
- 同一攻击节点上 2,000 个合法关联全部成功：`legit_control_completed=2000/2000`。
- 报告字段：`misaccepted=0`、`wrong_expected_kind=0`（没有“以错误错误码蒙混”的拒绝）、`drop_rate=1.0`、`misaccepted_examples=[]`。

## 并发在线稳定性与刁钻边界

- **单胜者**：200 组 × 16 协程在 `close(start)` 屏障后同时 `AcceptCommit` 同一令牌，汇总 `success=200 / reused=3000 / other_errors=0 / panics=0 / exact_one_winner_per_group=true`（官方 `TestConcurrentAcceptHasSingleWinner` 为 2 协程版本）。
- **顶替竞争**：100 组 × 16 协程并发对已预置 `2` 的 peer 发 7 种顶替帧，`replacement_race_rejected=1600`，原始 `2` 全部保留并完成：`replacement_race_originals_completed=100`，panic=0。
- **并发混合**：32 worker × 250 = 8,000 事件（脚本固化）与 64 worker × 500 = 32,000 事件（重压），合法流分别 3,000 / 12,000 全成功，恶意流 5,000 / 20,000 全部按预期拒绝，`malicious_accepted=0 unexpected_valid_errors=0 panics=0`。
- **时间窗翻转**：独立 flapper 协程忙等推进逻辑时钟，与 32/64 worker 的完整关联交错；8k 相位中 7,923 成功 + 77 次恰因跨窗被 `ErrTokenExpired` 拒绝（属预期边界结果），`other_errors=0 panics=0`；32k 重压相位 31,227 成功 + 773 跨窗预期拒绝，其余 0。
- **重连 churn**：32 worker × 10 轮“关联→断开→同址重启新元素”共 320 周期（重压 64×10=640），`errors=0 panics=0`，末次 32/64 个 peer 均回到 `associated`。
- **泄漏/死锁**：实现不创建任何 goroutine；harness 相位结束后 `runtime.GC()` 采样 goroutine 数 3→3（race 二进制 1→1）；所有压测进程均正常退出（脚本 `set -e` 全流程 exit 0），无死锁超时。
- **边界契约**（`validation/contract/sae_contract_test.go`，16 个测试，`go test -race -count=10` 通过）覆盖：空/纯空白/控制字符/129 字符 peer；空值/非数字/正负号/前导空格/`0x`/超大整数元素；`0`、单位元、`P` 越界、11 个非子群残基；弱群优先与大小写敏感；窗口 `now=9→10→19→20` 精确边界与负时钟；令牌 32 hex/随机性；钉住与幂等重复；跨源不消费；16 路单胜者与双令牌；失败预算跨 3 次重连耗尽→封锁→`ResetFailures` 恢复；令牌窗预算滚动恢复；待处理预算与 Disconnect 槽位释放；群运算缓存与 `MaxGroupOps=1/32`；快照时钟+未消费令牌恢复与四类损坏载荷隔离；重启后新元素新密钥；16×50 全流程并发；计数器记账。
- 官方用例重复：`go test ./tests/... -count=20`（脚本）与 `-count=100`（额外）均 `ok`；`go test -race ./... -count=1` 与契约 `-race -count=10` 均通过，race 验收 stderr 无 `DATA RACE`。

## 追踪与采样产物

- JSON 汇总报告：`validation/runs/latest-acceptance.json`（及同目录 `acceptance-<unix>.json` 多次运行留档）。
- JSONL 事件轨迹：`validation/runs/trace-<unix>.jsonl`，含窗口边界令牌生命周期、退化顶替、钉住原值、跨源令牌、属主对照与 12 路并发突发的完成顺序。
- CPU/内存 profile 与 Go execution trace：`.runtime/bench-cpu2.prof`、`.runtime/bench-mem2.prof`、`.runtime/sae-cpu.prof`（首次慢运行，定位 O(n²)）、`.runtime/sae-trace-run2.out`（`go tool trace` 可正常拆分并服务 `/` 与 `/trace.js`，HTTP 200）。
- 阶段日志：`.runtime/logs/acceptance-1.stdout|stderr`、`acceptance-2.*`、`race-acceptance.*`、`bench.log`、`.runtime/run-validation.log`。
- 基准（`sae_bench_test.go`，`go test -bench=. -benchtime=500ms .`）：`BenchmarkFullAssociation` ≈ 2.6–2.9 µs/op；`BenchmarkReceiveCachedElement` ≈ 212–220 ns/op；`BenchmarkConcurrentAcceptSingleToken` ≈ 40 ns/op（ contended 核销/重放快路径）。

## 复现命令

```bash
# 官方契约（环境内若默认 GOCACHE 只读，显式指到可写目录）
export GOCACHE=$PWD/.runtime/gocache GOTMPDIR=$PWD/.runtime/gotmp
go test ./... -count=1
go test ./tests/... -count=20
go test -race ./... -count=1
go test -race ./validation/contract/... -count=10

# 一键完整验收（gofmt/vet/官方×20/race/契约×10/bench/两次10万/race 2万）
bash validation/run_validation.sh            # FULL_RUNS=3 可增加全量次数

# 单独运行 10 万混合验收（自定义并发/规模）
go run ./validation/sae_acceptance \
  --associations 20000 --attacks 100000 \
  --workers 32 --events-per-worker 250 \
  --outdir validation/runs \
  --cpuprofile .runtime/sae-cpu.prof --trace-out .runtime/sae-trace.out

# race 插桩采样
go build -race -o .runtime/sae-acceptance-race ./validation/sae_acceptance
.runtime/sae-acceptance-race --attacks 20000 --workers 32 \
  --events-per-worker 100 --baseline-rate 1 --outdir .runtime/race-runs-final
```

## 交付文件

- `sae_commit_exchange.go`：完整实现（状态机、校验、令牌、原子核销、KDF/Confirm、快照、预算与计数器）。
- `sae_bench_test.go`：热路径基准。
- `validation/contract/sae_contract_test.go`：16 个刁钻边界/安全不变量契约测试。
- `validation/sae_acceptance/main.go`：目标一采样 + 目标二 10 万混合流 + 并发/翻窗/重连相位 + JSON/JSONL/profile/trace 产出的验收程序。
- `validation/run_validation.sh`：可重复终端验收流水线。
- `validation/runs/`：历次 JSON 报告与 JSONL 轨迹证据。
