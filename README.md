# batch67-go-safety-vuln-03

模块路径：`gsb/batch67-go-safety-vuln-03`
包名：`task`
实现文件：`idn_homograph_gate.go`
用例目录：`tests/`

## 题面

把品牌词里的拉丁字母换成外形相近的西里尔字母后，这类域名被当作正常域名放行；反过来，完全由希腊字母组成的合法品牌域名却被判成同形并被拒绝。品牌词中间夹入零宽字符时比对直接漏过，某些标签编码再解码已经对不上，评估仍然继续往下比对。同一份词表下重复采样，结论还会随域名出现顺序变化。

目标：必须在真实运行/采样/压测中复现并定位，只读源码无法判断。目标一：单次判定的计算成本，验收阈值 候选品牌不超过 8 个、编辑距离计算不超过 64 次、缓存命中时为 0 次；目标二：判定准确率，验收阈值 纯外文合法域名误判为零、混写近似品牌 100% 判同形、往返不一致标签 100% 拒绝。同时必须保证并发在线稳定性（无崩溃、死锁、泄漏）与刁钻边界（空值、重复、越界、时序交错）不退化；必须使用终端工具链反复运行、采样、压测与追踪验证，只读源码无法判断。两者相互制约，允许的权衡是用剪枝和缓存减少比对次数，但不得以牺牲任一目标为代价，不能剪掉文字混用检查或跳过往返核验，也不能让上一代词表的旧结论继续命中；验收必须同时满足两个阈值，并保证功能正确。

## 运行方式

```bash
go build ./...
go vet ./...
go test ./...
```

## 实现要点

- `idn_gate.go`：`IdnHomographGate` 公共 API、快照代际、有界 LRU verdict 缓存、候选预算、局部编辑距离预算和确定性候选选择。
- `idn_unicode.go`：剥离零宽/变体选择符等不可见格式字符，折叠全角与兼容字符，建立西里尔/希腊视觉骨架映射，并按固定脚本表识别 `Latin` 与非拉丁文字混用。
- `idn_punycode.go`：标准库外的 RFC 3492 Punycode 解码/编码；ACE 标签必须通过 decode 后 canonical re-encode 一致性校验。
- `tests/test_idn_homograph_gate_test.go`：题目随仓官方接口测试。
- `tests/runtime_acceptance_test.go`：准确率、成本、缓存零增量、顺序无关、边界、32 worker 并发和快照/恢复交错验收。
- `cmd/idnlab/main.go`：可重复采样、合同样本、成本/顺序检查、并发压测和 CPU/mem/trace profile 的终端实验室。

判定顺序固定为：解析域名 → 每个标签长度检查 → Punycode/Unicode 往返核验 → 规范化与骨架化 → 脚本混用检查 → 仅在对应 TLD 品牌组内做候选比较 → 同时满足“品牌近似”和“Latin＋非拉丁混用”才判 `homograph`。纯希腊/西里尔等单一非拉丁文字即使骨架接近品牌，也保持 `normal`。Punycode 往返失败在任何品牌比对之前返回 `ErrPunycodeRoundTrip` 并计入 `Rejected`。

## 运行时验收与证据

一键执行格式化、Python IDNA/Punycode 预言机、`go vet`、构建、详细测试、`-race -count=5`、普通 `-count=20`、`GOMAXPROCS=1 -race -count=3`、trace/profile、benchmark、50k 采样压测、5 次重复、race lab 和 100k soak：

```bash
./scripts/run_verification.sh
```

脚本使用 `/tmp/gsb-idn-go-build` 与 `/tmp/gsb-idn-go-path` 作为默认 Go 缓存/GOPATH，可通过同名环境变量覆盖。完整报告写入 `artifacts/verification/SUMMARY.txt` 和 `artifacts/verification/*.json`。

最近一次最终代码运行结果（Go 1.23.4/linux/amd64）：

- Go 测试：根包 4 个 Punycode/Levenshtein/LRU 测试与 `tests` 包 22 个测试（15 个官方接口测试 + 7 个运行时验收/边界测试）全部通过；`go test ./... -race -count=1 -shuffle=74316` 通过，证据见 `artifacts/verification/15-race-shuffle-74316.log`。
- 准确率语料：新增运行时语料为 186 个混写攻击全部 `homograph`，537 个纯外文样本全部 `normal` 且 `MixedScript=false`，14 个普通样本全部 `normal`，10 个坏往返标签全部返回 `ErrPunycodeRoundTrip`。
- Lab 合同语料：攻击 `109/109`、纯外文 `1012/1012`、普通 `12/12`、坏往返 `10/10`；5 个 shuffle seed、每 seed 1143 个样本，顺序不一致为 0。
- 成本阈值：单次判定最大实际 Levenshtein 调用 `7/64`，候选检查 `8/8`；缓存命中相对首次判定的 ED/候选增量均为 `0/0`。
- 缓存边界：`idn_gate_cache_test.go` 写入 4164 个不同域名后，LRU map/list 均严格保持 4096 项，最旧键被淘汰；返回 verdict 的切片不与缓存别名；Publish 换代后缓存立即清空。
- 稳定性：50,000 例/16 workers 完成且 `unexpected=0`；race-enabled 3,000 例通过；100,000 例/32 workers soak 完成且 `unexpected=0`。`run_verification.sh` 生成的主日志和 JSON 报告扫描无 `DATA RACE`、`deadlock` 或 `fatal error`；下文记录的历史 panic 是模糊探针发现并已修复的边界缺陷。
- 模糊边界：独立探针执行 1,000,000 次随机/畸形域名 `Evaluate` 和 100,000 次畸形 `RoundTrip`，普通与 `-race` 构建均无 panic；探针曾发现单标签根点输入 `abc.` 导致 `analyses[len-2]` 越界，已在 `parseDomainLabels` 修复并加入 `tests/runtime_boundary_fuzz_test.go`。发现日志见 `artifacts/verification/16-fuzz-found-single-root-panic.log`，修复后日志见 `artifacts/verification/16-fuzz-probe.log` 与 `artifacts/verification/17-fuzz-race.log`。
- 变异验证：在 `/tmp` 最终代码副本中分别关闭混用门、零宽剥离、ACE 往返错误传播、发布清缓存和根点护栏，对应官方/验收测试均失败；记录见 `artifacts/verification/mutation/MUTATION-SUMMARY.txt`。
- 原始桩基线：`artifacts/verification/00-baseline-stubs.log` 与本轮从 `HEAD` 干净导出重跑的 `artifacts/verification/00-baseline-stubs-rerun.log` 均显示官方 15 个测试因 `not implemented` 失败。

也可以单独运行实验室：

```bash
go run ./cmd/idnlab -cases 50000 -workers 16 -report /tmp/idn-lab.json
go run -race ./cmd/idnlab -cases 3000 -workers 8 -report /tmp/idn-lab-race.json
```
