# batch67-go-infra-metric-downsample-rollup

- 模块路径：`gsb/batch67-go-infra-metric-downsample-rollup`
- 包名：`task`
- 实现文件：`metric_downsample_rollup.go`
- 核心类型：`MetricRollup`
- 用例目录：`tests/`

## 题面

相邻的原始桶合并成汇总桶之后，再补一个样本，值被悄悄加进汇总桶，单桶计数与总和都比合并前多一份；汇总之后的桶清单里，汇总桶排在原始桶后面，按时间逐项看过去顺序是断的。用汇总之前的快照恢复整份成功，快照之后才有的样本与合并被回退掉，取到的值与桶清单互相矛盾；调用方改掉桶清单里的一项再取值，值跟着清单一起变。五万个原始桶并存时，一次合并与一次取值从不足一毫秒涨到几十毫秒，常驻内存翻倍，单轮合并检查的桶数随总量上涨。

目标：让原始桶、汇总桶与样本计数始终共用同一份事实，并能互相核对。目标一：已经合并的窗口不得再接受新的原始样本，同一分钟只能按当前桶状态计入一次；快照之后发生合并或新样本的，用这份快照恢复必须整份拒绝，且现有桶、样本数、总和与代际逐项不变；汇总桶的计数与总和必须等于合并前样本之和，桶清单必须按起始时间确定升序，取回的桶清单不得被调用方改写。目标二：五万个原始桶并存时，一次合并与一次取值的 p99 不高于五毫秒，常驻内存不高于六十四兆，单轮合并检查的桶数不超过三十二个；每轮最多处理配置给定的桶数，桶继续增加也不得抬高单次开销。两边指标同时达标才算过关，单边满足不作数。。

## 机制

指标降粒度聚合把原始桶、汇总桶、样本计数与待确认样本放在同一份状态里。观测把样本计入所在分钟；删除度由基础粒度与汇总粒度推出，落在汇总窗口内的样本归入同一个窗口。合并按轮进行，每轮只检查预算内的原始桶，把同一窗口里至少两个原始桶合成一个汇总桶，汇总桶的计数与总和等于被合并样本之和；每一轮都推进变更代次与代际，即使本轮没有可合并的窗口。已经汇总的窗口拒绝新的原始样本。两段式观测在准备时记录分钟、数值、变更代次与代际，确认时按当前桶表重判，窗口已被合并则拒绝。快照带桶表、样本计数、总和、变更代次与代际；快照之后发生合并或新样本的现场，恢复整份拒绝。

## 对外方法

构造函数返回可用对象。`Config`、`Generation`、`Epoch`、`SampleCount`、`TotalSum`、`BucketCount`、`RawBucketCount`、`MergedBucketCount`、`PendingObserves`、`Latest`、`Bucket`、`Value`、`Buckets`、`BucketView`、`RawBuckets`、`MergedBuckets`、`Stats`、`Audit` 只读当前状态；`Configure`、`Observe`、`BeginObserve`、`CommitObserve`、`AbortObserve`、`Compact`、`Snapshot`、`Restore` 在桩状态下返回未实现错误。

## 运行方式

```bash
cd "/mnt/d/CC-领域专项/工作区/batch67-go-4p/batch67-go-infra-metric-downsample-rollup"
export GOCACHE=/home/admin/.cache/go-build-4p
gofmt -w .
go build ./...
go vet ./...
go test ./... -count=1 -v
```

桩状态下 15 条用例全部失败（15 FAIL / 0 PASS / 0 SKIP），实现完成后应全部通过。
