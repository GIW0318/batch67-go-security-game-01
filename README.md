# batch67-go-safety-auth-08

模块路径：`gsb/batch67-go-safety-auth-08`
包名：`task`
实现文件：`smime_signature_verify.go`
用例目录：`tests/`

## 题面

签名邮件的结论和实际覆盖范围对不上：签名部分验通之后，在覆盖声明之外追加的附件也被显示为已签名；反过来，签名时刻有效、如今已吊销的邮件被判失败，而签名时已过期、当前重新签发的邮件却被接受。同一封邮件在两种封装之间转换一次，结论又翻转，边界串或传输编码改动一个字符也时好时坏。状态快照刷新之后，部分旧结论继续沿用，看不出是按哪个时刻判断的。

目标：必须在真实运行、报文采样与验签追踪中复现并定位，只读源码无法判断。目标一：覆盖与时刻判定的准确率，验收阈值在覆盖外附件、边界或编码不符、签名时刻与当前吊销状态不同的 2 万封样本上误标已验证 0 封。目标二：核验成本，验收阈值单封邮件的部件扫描不超过 256 个、单部分字节不超过 1 MB，同键二次验签命中缓存且平均耗时不超过 5 毫秒。同时必须保证并发在线稳定性（无崩溃、死锁、泄漏）与刁钻边界（空值、重复、越界、时序交错）不退化；必须使用终端工具链反复运行、采样、压测与追踪验证，只读源码无法判断。两者相互制约，允许的权衡是在规范化与解封装的先后之间、在缓存粒度与重验次数之间取舍，但不得以牺牲任一目标为代价；验收必须同时满足两个阈值，并保证功能正确。

## 运行方式

```bash
go test ./...
```

## 验收与追踪

`go test ./... -count=1` 同时运行官方契约测试、边界/并发测试，以及内置的 20,000 样本门槛测试 `TestAcceptanceMatrixMeetsRequiredThresholds`。

在默认 Go 缓存目录只读的环境中，可显式指定可写缓存：

```bash
export GOCACHE=/tmp/uid74274-gocache
export GOPATH=/tmp/uid74274-gopath
```

复现目标一、目标二和并发稳定性：

```bash
go test ./... -count=1
go test -race ./... -count=1

go run ./cmd/smime-acceptance -samples 20000 \
  -report artifacts/final-acceptance-20k-report.json \
  -text artifacts/final-acceptance-20k-report.txt

go run ./cmd/smime-trace -out artifacts/final-trace-examples.jsonl

go run ./cmd/smime-stress \
  -workers 256 -iterations 2000 -messages 64 -refresh-generations 500
```

验收不变量：

- 每个已注册附件的 `PartID` 都必须出现在 `Signature.CoveredParts`；覆盖外附件在摘要核验前拒绝。
- 证书有效期按 `Signature.SignedAt` 判断；吊销时间早于或等于签名时间才拒绝，签名后吊销保留 `verified + revokedAfterSigning`。
- 边界、Content-Type、Transfer-Encoding 使用精确声明比对；CRLF 规范化是确定性的。
- 缓存按消息 ID 存取，但只在同一 `StatusGeneration` 且快照未过 `ExpiresAt` 时命中；刷新快照会清空缓存。
- 首次 miss 扫描并计算摘要；同键二次调用走缓存，追踪中 `partsScanned=0`。
