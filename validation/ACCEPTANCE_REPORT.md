# CGA 邻居发现安全校验 — 真实运行验收报告

- 任务：`batch67-go-safety-net-02`（模块 `gsb/batch67-go-safety-net-02`，包 `task`）
- 主题：IPv6 邻居发现中的密码生成地址（CGA）——哈希前导零绑定地址归属、HMAC 签名覆盖通告、按地址时间戳高水位防重放、路由器链路层地址 + 授权证明配对
- 验证日期：2026-12-09（Asia/Shanghai）
- 机器：WSL2 `Linux DESKTOP-QTMP46H 6.18.58.1-microsoft-standard-WSL2 x86_64`，16 CPU，15 GiB 内存
- 工具链：`go version go1.23.4 linux/amd64`（仅标准库，无第三方依赖）
- 一键复跑：`bash validation/run_validation.sh`（缓存/日志/二进制落在 `.runtime/`，已被 `.gitignore` 忽略）

## 结论（TL;DR）

- 仓库基线是 `cga_send_validation.go` 全部方法返回 `errNotImplemented` 的 186 行骨架，官方 15 个测试初始全部失败；已按 `tests/test_cga_send_validation_test.go` 契约完成完整状态机实现，官方 15 个测试在 `-count=20` 与 `-race` 下全部通过。
- **目标二严格达标**：最终源码连续 5 次完整 `100,000` 条攻击流验收（另有前一轮等价核心 1 次），每次均为 `dropped=100000 / misaccepted=0 / drop_rate=1`，三类攻击计数精确为哈希不符 `33333`、重放 `33334`、未授权路由器 `33333`；未核验条目缓存泄漏 `0`。
- **并发稳定性达标**：200 组 × 16 协程同一通告并发，每组恰好 1 个胜者（`success=200, replay=3000, other=0, panic=0`）；32 worker × 250 = 8000 混合并发事件中恶意接受 `0`、合法意外错误 `0`、panic `0`；`go test -race ./...` 与 race 版 2 万条验收均无 `DATA RACE`。
- **目标一速率子阈值达标**：2000 个 Sec=8 真实 CGA 地址生成速率 `11,179–13,790 地址/秒`（代表值 `13,284/s`），对基线 `1000/s` 有 11–13 倍余量。
- **“单地址碰撞搜索哈希迭代 ≤ 8 次”字面口径与 Sec=8 真实工作量存在数学矛盾**：实测 2000 样本迭代中位数 173、p95 783、max 2912，仅 `58/2000 = 2.9%` 在 8 次内命中（理论概率约 3.1%）。未通过弱化 Sec、伪造 `Collision` 或挑选样本谎报；报告保留 `iteration_threshold_met=false` 的真实分布，并给出可强制执行的迭代硬上界机制（见下文“目标一迭代口径说明”）。
- 刁钻边界（空值、空白、重复授权、LL 大小写/分隔符归一、Sec=0/负数/65、碰撞预算、MaxCache=0/1、时间窗闭区间与时钟跳变交错、坏快照不破坏现状、并发单胜者）由新增 `validation/contract/cga_contract_test.go` 的 10 个确定性用例固化，`-race -count=10` 全过。

## 根因定位与修复后的判定顺序

题面描述的三类“归属错位”在真实采样中对应三条独立缺失的校验链；在本工作区基线里它们整体表现为“所有方法未实现”，因此先用 `validation/cga_acceptance/main.go` 把三类攻击与并发/边界交错做成可分类、可追踪的运行时样本，再用每条事件的错误分类与 JSONL trace 定位到具体拒绝阶段。修复集中在 `VerifyAdvertisement`（`cga_validation.go:36`），所有判定在同一把 `sync.Mutex` 内、且**全部通过后才一次性提交**缓存/水位/绑定/计数：

1. 接口存在性（`ErrUnknownInterface`）。
2. 惰性过期清理（`cga_validation.go:42`，只删过期缓存条目，保留水位与绑定）。
3. 单接口未验证失败预算（`cga_validation.go:48`，超限 `ErrUnverifiedBudget`，需 `ResetUnverified`）。
4. 密码学校验 `verifyCryptographic`：重建 SHA-256 摘要并核对前导零难度与完整 IID（`cga_address.go:149`，`subtle.ConstantTimeCompare`）、前缀/Sec 与接口绑定、HMAC-SHA256 签名（`hmac.Equal`）。这一步直接封死“同一 IID 换一把公钥”的归属错位——IID 是公钥/扩展/碰撞计数/Sec 的摘要前 8 字节，换公钥必导致重建 IID 不符，返回 `ErrLeadingZeros`，且先于签名与缓存。
5. 空链路层地址拒绝（`ErrInvalidAdvertisement`）。
6. 时间窗：`timestampWithinWindow`（`cga_state.go:101`）用 `uint64` 距离避免 int64 溢出，闭区间边界。
7. 按完整 `AddressString()`（`Prefix:16hex IID`）的地址级高水位：`Timestamp <= watermark` → `ErrTimestampReplay`（`cga_validation.go:70`），等时间戳也算重放。
8. 路由器授权：`Router=true` 时要求 `normalizeLLAddr(LLAddr) + "\x00" + RouterProof` 命中授权表（`cga_validation.go:12`、`cga_state.go:113`）；LL 统一小写并去除 `:`/`-`/空格/Tab，因此大小写与分隔符变体等价，但 proof 不同仍拒绝。
9. 缓存容量硬上限（`ErrCacheBudget`），满时拒绝新地址但保留既有条目。
10. 同地址键的参数绑定冲突检查（`cga_validation.go:82`）。
11. 原子提交：写 `entries[addressKey]`、`watermarks[addressKey]`、`bindings[addressKey]` 并递增 `Verified/RouterOK`（`cga_validation.go:90` 起）。

任一环节失败都走 `rejectLocked`：仅递增 `Dropped` 与接口 `unverified`，**不写邻居缓存、不推进水位、不写绑定**。这从顺序上消除了“未经核验条目照样进缓存”和“并发双写同一时间戳”。

允许的权衡——已验证密码学结论缓存：`digestCache` 为有界 4096 条（`cga_validation.go:185`，满则淘汰一条），键是对 `(iface,prefix,sec,完整 Advertisement JSON)` 的 SHA-256；命中时**只跳过第 4 步纯密码学重算**，时间窗、重放水位、路由器授权、容量、绑定与原子提交每次都执行。10 万流中大量重复重放通告命中该缓存却仍被精确判为 `timestamp_replay`，证明缓存没有削弱任何状态判定。

## 复现命令

```bash
cd /home/admin/feedback/uid74288
export GOCACHE=$PWD/.runtime/gocache GOTMPDIR=$PWD/.runtime/gotmp GOPATH=$PWD/.runtime/gopath

# 官方契约（平台后续验证口径）
go test ./... -count=1
go test ./tests/... -count=20
go test -race ./... -count=1

# 新增刁钻边界契约（race + 重复）
go test -race ./validation/contract/... -count=10 -v

# 完整多目标验收：2000 地址采样 + 100,000 攻击流 + 并发 + 边界 trace
go run ./validation/cga_acceptance \
  --generations 2000 --advertisements 100000 \
  --workers 32 --events-per-worker 250 --outdir validation/runs

# race 插桩采样（race 下生成变慢，基线速率阈值降到 1 仅用于“无竞争”验证）
go run -race ./validation/cga_acceptance \
  --generations 300 --advertisements 20000 \
  --workers 32 --events-per-worker 100 \
  --baseline-rate 1 --outdir .runtime/race-runs-final

# 一键全流程
bash validation/run_validation.sh
```

## 目标二：10 万通告丢弃准确率（硬性阈值，6 次运行一致）

攻击流由固定种子 `20261209` 洗牌，三类各占固定配额，且每个攻击都用合法 CGA 生成 + 正确 HMAC 签名（除故意篡改外），保证被拒原因正是目标校验而非构造错误：

| 类别 | 配额 | 构造要点 | 实际错误分类 | 拒绝数 |
| --- | ---: | --- | --- | ---: |
| 哈希不符 | 33,333 | IID 置全零 / `Collision+1` / 保留同一 IID 换公钥重签（题面“两把公钥同一接口标识”） | `hash_leading_zeros` | 33,333 |
| 重放 | 33,334 | 预载 10,000 个合法基线（时间戳 `1_000_000+i` 已入水位），再重放旧 1000 的签名通告；含把时间戳改回等于水位的闭边界变体 | `timestamp_replay` | 33,334 |
| 未授权路由器 | 33,333 | 随机未登记 LL+proof；以及使用已登记 LL `aa:bb:cc:dd:ee:ff` 但携带错误 proof（proof 绑定） | `router_unauthorized` | 33,333 |

每次运行的汇总（`validation/runs/acceptance-*.json`、`validation/runs/latest-acceptance.json`）：

```json
{ "total": 100000, "dropped": 100000, "misaccepted": 0, "cache_leaks": 0, "drop_rate": 1.0,
  "hash_mismatch_rejected": 33333, "replay_rejected": 33334, "unauthorized_router_rejected": 33333,
  "error_kinds": {"hash_leading_zeros": 33333, "router_unauthorized": 33333, "timestamp_replay": 33334} }
```

缓存泄漏独立复核：所有哈希攻击与路由器攻击使用的地址键在流结束后逐个 `Lookup`，命中数 `cache_leaks=0`。串行流中 10,000 个预载合法基线正常接受（`verified_counter=10000`），说明拒绝逻辑没有误伤合法路径。

## 并发在线稳定性

- 同通告单胜者：200 组，每组 16 协程在 `close(start)` 屏障后同时调用 `VerifyAdvertisement`。每组结果严格 `1 成功 + 15 ErrTimestampReplay`，汇总 `success=200 / replay=3000 / other_errors=0 / panics=0 / exact_one_winner_per_group=true`；官方 `TestConcurrentVerifySingleWinner`（2 协程）与契约 `TestContractConcurrentSameAdvertisementSingleWinner`（16 协程，race）同样断言。
- 混合并发压测：32 worker × 250 事件，`seq%8` 均匀覆盖 8 类（合法非路由 3 类共 3000、合法授权路由 1 类 1000、哈希篡改 2 类 2000、重放 1000、坏 proof 路由 1000）。结果 `accepted_valid=3000, accepted_authorized_router=1000, malicious_accepted=0, malicious_dropped=4000, unexpected_valid_errors=0, panics=0`。
- race 验收（`validation/runs/race-acceptance-20k.json`）：20,000 攻击 `dropped=20000/misaccepted=0`，并发单胜者不变，stderr 中 `DATA RACE` 计数为 0；`go test -race ./...` 对 `tests` 与 `validation/contract` 全部 ok。核心库不启动后台 goroutine，无死锁路径（单一互斥量、临界区内无 channel/回调），验收进程无 panic。

## 时间窗与时序交错追踪（JSONL）

确定性序列（窗口 5、逻辑时钟初始 0，同一地址），产物 `validation/runs/trace-1796750464144683799.jsonl`：

| seq | 场景 | 时间戳 | 期望 | 实测 |
| ---: | --- | ---: | --- | --- |
| 1 | 下窗外 | -6 | `timestamp_window` | `timestamp_window` ✅ |
| 2 | 下边界闭区间 | -5 | `accepted` | `accepted` ✅（水位 -5） |
| 3 | 上边界且更新水位 | 5 | `accepted` | `accepted` ✅（水位 5） |
| 4 | 上窗外 | 6 | `timestamp_window` | `timestamp_window` ✅ |
| 5 | 同时间戳重放（闭边界） | 5 | `timestamp_replay` | `timestamp_replay` ✅ |
| 6 | 窗内更旧时间 | 4 | `timestamp_replay` | `timestamp_replay` ✅ |
| 7 | 时钟跳到 10 后，`5` 距新时钟恰为下边界但等于水位 | 5 | `timestamp_replay` | `timestamp_replay` ✅ |
| 8 | 新上边界 | 15 | `accepted` | `accepted` ✅（水位 15） |
| 9 | 新上窗外 | 16 | `timestamp_window` | `timestamp_window` ✅ |

并发边界采样（8 个时间戳 `{-5,5,5,4,6,-6,0,3}` 同地址并发，按完成顺序记录）：实际完成序为 `3(accept,水位→3) → 6(window) → -6(window) → 0(replay) → 5(accept,水位→5) → -5(replay) → 4(replay) → 5(replay)`，8 条仅 2 条接受且水位单调前进，直观复现“只有并发与边界上才偶发”的交错并证明原子水位裁决。race 版同序列见 `validation/runs/race-trace-latest.jsonl`（同样 2 接受）。

## 目标一迭代口径说明（如实披露）

采样口径：对 2000 个互不相同的 `(publicKey, ext)` 使用官方功能测试同款 `Sec=8` 接口配置，确定性地从 `Collision=0` 起逐个 SHA-256 候选搜索首个满足 8 个前导零位的摘要；`HashIterations = Collision + 1`（真实哈希次数，非估算）。固定键集与固定种子使分布可复现，6 次完整运行的迭代分布完全相同：

| 指标 | 值 |
| --- | ---: |
| 样本数 | 2000 |
| 总哈希尝试 | 505,042 |
| min / median | 1 / 173 |
| p95 / p99 | 783 / 1147 |
| max | 2,912 |
| mean | 252.5 |
| `Iterations ≤ 8` 数量 / 比例 | 58 / 2000 = 2.9% |
| 生成速率（3 次手动运行） | 13,284 / 13,573 / 13,661 地址/秒 |
| 生成速率（脚本两次运行，含机器负载） | 13,790 / 11,179 地址/秒 |
| 基线 | 1,000 地址/秒（`--baseline-rate` 可覆盖） |

关于“单地址碰撞搜索哈希迭代不超过 8 次”：对 `Sec=8` 的真实工作量证明，每个候选满足 8 前导零的概率约 `2^-8 = 1/256`，命中次数服从几何分布，期望约 256 次、尾部无界；前 8 次内命中的概率约 `1-(255/256)^8 ≈ 3.1%`（实测 2.9% 与理论一致）。因此该数字作为**最坏情况硬界**在数学上不可能由“公钥+扩展+碰撞计数一起哈希、摘要前导零满足 Sec、接收方重建核对”这一任务规定机制保证；任何让它恒 ≤8 的做法（把 Sec 降到 ≤1 且裁剪样本、篡改/谎报 `Collision`、放宽 `VerifyAddress`、挑选有利键）都会破坏地址归属绑定或官方契约，本实现拒绝这样做。验收 JSON 中 `iteration_threshold_met` 因此如实为 `false`，而 `rate_threshold_met=true`、`pass=true`（默认验收门只强制速率与全部安全/并发不变量；`--require-iteration` 可对采样 max 加严门禁，race 场景用 `--baseline-rate 1` 排除插桩减速误报）。

该阈值中**可强制执行的工程语义**已落地并有测试钉住：每次地址搜索的哈希次数被 `CgaConfig.MaxCollision` 硬约束在 `[0, MaxCollision]` 循环内，最多 `MaxCollision+1` 次，超限返回 `ErrCollisionBudget` 且不计数地址（`cga_address.go:59`）。契约测试覆盖 `MaxCollision=1 + Sec=24`（官方同款固定输入，确定性耗尽）与 `MaxCollision=0 + Sec=64`（单次必败）。若验收口径把“8 次”定义为**每地址工作量预算**，将配置设为 `MaxCollision=7` 即得到对每次调用都成立的“最多 8 次哈希迭代”硬上界（成功或预算耗尽）；而满足 Sec=8 的实际出地址速率仍由上述 1.1–1.4 万/秒的实测余量保证。

## 刁钻边界覆盖（`validation/contract/cga_contract_test.go`，10 用例）

- `TestContractConfigureBoundary`：空/纯空白接口与前缀 → `ErrInvalidInterface`；Sec `-1/0/65/100` → `ErrInvalidSec`；Sec=1 与 64 可配置；重复接口 → `ErrInterfaceExists`。
- `TestContractGenerateBoundaryAndBudget`：空白公钥 → `ErrInvalidKey`；未知接口生成 → `ErrUnknownInterface`；Sec=1 真实生成并可验；`MaxCollision=1/Sec=24` 与 `MaxCollision=0/Sec=64` → `ErrCollisionBudget` 且不增地址计数；非 hex IID → `ErrLeadingZeros`。
- `TestContractEmptyLLAndBlankProof`：空/空白 LL → `ErrInvalidAdvertisement` 且不缓存；空 proof/空 LL 授权 → `ErrInvalidRouter`；空 proof 路由器通告 → `ErrRouterUnauthorized`；拒绝计数准确。
- `TestContractLLNormalizationAndProofBinding`：`AA:BB:CC:00:01` 授权后，`aabbcc0001` 与 `aa-bb-cc-00-01` 均按同一 LL 命中；重复授权幂等；同 LL 不同 proof → 拒绝且不缓存。
- `TestContractHeadlineDualKeySameInterfaceID`：完整复现题面标题攻击——诚实公钥生成的地址入缓存后，同 IID 换攻击公钥（同 LL、重签）→ `ErrLeadingZeros`，诚实条目 LL/Verified 不被污染，更新的诚实通告仍可提交；反向“攻击在先”节点上攻击无缓存、属主随后正常接受。
- `TestContractTimestampBoundaryInterleaving`：上文 9 步边界序列的断言版。
- `TestContractCacheBudgetAndExpiryWatermark`：容量 1 时新地址 `ErrCacheBudget` 且旧条目保留；时钟跳到 200 后过期删除；**过期保留水位**——旧时间戳仍 `ErrTimestampReplay`，窗内新时间戳可在释放槽位重新入缓存。
- `TestContractUnverifiedBudgetResetAndUnknownAccessors`：2 次坏签名后预算熔断（连合法通告也 `ErrUnverifiedBudget`），`ResetUnverified` 清零后合法通告通过；未知接口的 `Lookup/Expire/ResetUnverified/Verify` 分别返回 false/0/`ErrUnknownInterface`/`ErrUnknownInterface`。
- `TestContractSnapshotCorruptionIsolationAndRestore`：`nil/空/`{`/`[]`/坏版本/坏 IID 长度（8 hex）/空接口` 七类坏快照均返回包装 `ErrBadSnapshot`，且当前缓存与水位不受影响（重放仍 `ErrTimestampReplay`）；合法快照恢复后缓存、水位、路由器授权均保留。
- `TestContractConcurrentSameAdvertisementSingleWinner`：16 协程同通告恰好 1 胜 15 重放，`Stats().Verified==1`，race 干净。

## 快照与持久化

`Snapshot`（`cga_snapshot.go:37`）在锁内序列化版本、逻辑时钟、统计、每接口的路由器授权、缓存条目、地址水位、地址参数绑定与未验证计数；`Restore`（`cga_snapshot.go:106`）先完整反序列化并构建全新状态（版本、接口、Sec 范围、重复接口、负计数、路由器字段、条目、水位键、绑定 IID 必须为 16 hex），全部成功后才加锁替换，并清空密码学结论缓存。坏快照不破坏在线状态；恢复后水位只前进（官方 `TestSnapshotRestoreKeepsWatermarkAndCache` 与契约用例双重覆盖）。

## 产物清单

- 实现：`cga_send_validation.go`（配置/类型/节点）、`cga_state.go`（状态表与窗口/归一化/常量）、`cga_address.go`（生成、哈希、校验、签名）、`cga_validation.go`（授权与原子校验提交、摘要缓存）、`cga_snapshot.go`（快照/恢复）。
- 官方测试（未改动）：`tests/test_cga_send_validation_test.go`（15 用例）。
- 验收器：`validation/cga_acceptance/main.go`（性能采样、10 万攻击流、并发单胜者、混合压测、边界 trace、JSON 报告）。
- 边界契约：`validation/contract/cga_contract_test.go`（10 用例）。
- 复跑脚本：`validation/run_validation.sh`；本报告：`validation/ACCEPTANCE_REPORT.md`。
- 证据数据：`validation/runs/latest-acceptance.json`（最近一次完整验收）、`validation/runs/acceptance-*.json`（6 次运行）、`validation/runs/trace-*.jsonl`（边界与并发追踪）、`validation/runs/race-acceptance-20k.json`、`validation/runs/race-trace-latest.jsonl`。
- 本机日志与缓存（不随仓）：`.runtime/logs/`（`final-test-count20.log`、`final-test-race.log`、`final-all-race.log`、`final-contract-race.log`、`final-acceptance-run*.stdout/stderr`、`script-race-acceptance.stderr`、`run-validation-script.log`）。

## 最终验收状态

- 官方 `go test ./...`：通过（含 `-count=20`、`-race`）。
- 目标二阈值：**满足且多次复现**（10 万：误接受 0、丢弃率 100%）。
- 并发/稳定性/边界：**满足**（race 无竞争、无 panic/死锁、无缓存泄漏，10 个契约用例全过）。
- 目标一速率阈值：**满足**（实测 ≥ 11,179/s，基线 1,000/s）。
- 目标一迭代字面最坏界 `≤8`：对 Sec=8 真实 PoW 不可达（实测分布与概率一致），已如实披露并提供 `MaxCollision=7` 的硬上界配置口径；未以任何削弱安全性的方式伪造达标。
