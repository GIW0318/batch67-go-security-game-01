# batch67-go-infra-mvcc-version-gc

- 模块路径：`gsb/batch67-go-infra-mvcc-version-gc`
- 包名：`task`
- 实现文件：`mvcc_version_gc.go`
- 核心类型：`MVCCVersionLedger`
- 用例目录：`tests/`

## 题面

把每个键保留的版本数调小之后，本该继续可用的旧读快照忽然读不到旧值，读出来的版本号与活跃读表对不上；用调整之前取下的快照恢复，恢复反而被拒绝，版本被裁到了新保留数以下。回收只按最新保留数截断，一个更早开始、还没有结束的读仍然指着旧版本，回收之后再去读直接报没有可见版本，活跃读表里却还挂着它。直读版本链的入口把内部链直接交出去，调用方改一条版本，账里的值就跟着变，活跃读看到的版本与新链对不上。五万条版本并存时，一次回收与一次版本链查看从不足一毫秒涨到几十毫秒，常驻内存翻倍，单轮回收检查的版本数随总量上涨。

目标：让版本链、活跃读表与保留数始终共用同一份事实，并能互相核对。目标一：保留数收缩必须被接受，自产快照必须被恢复路径接受且版本数不得被裁到新保留数以下；回收只能删除低于最老活跃读快照的版本，活跃读仍然需要的版本一律保留；直读版本链必须与活跃读表一致，版本链只能被读出、不能被改写。目标二：五万条版本并存时，一次回收与一次版本链查看的 p99 不高于五毫秒，常驻内存不高于六十四兆，单轮回收检查的版本不超过三十二条；每轮回收最多处理配置给定的版本数，版本继续增加也不得抬高单次开销。两项目标互为约束，只满足其中一条不算通过，也不允许用放宽一条去换另一条好看。

## 机制

多版本账本把版本链、写序号、活跃读表、保留数、准备回收表与代际放在同一份状态里。写入追加一个版本并推进写序号；读按给定快照序号取该序号可见的最新版本；活跃读按序号计数，最老活跃读决定回收水位。回收删除同时低于水位与超出保留数的版本，按预算分轮进行；两段式回收在准备时记下水位与候选数，提交时按当前水位与当前保留数重判。快照带上版本链、写序号、活跃读与计数；恢复必须接受自产快照，不得按新保留数裁剪。

## 对外方法

构造函数返回可用对象。`Config`、`Generation`、`WriteSeq`、`OldestSnapshot`、`ActiveReads`、`PendingCompactions`、`KeyCount`、`Keys`、`Versions`、`Stats`、`Reconcile` 只读当前状态；`Configure`、`Write`、`Read`、`ReadLatest`、`ReadRaw`、`BeginRead`、`EndRead`、`Compact`、`BeginCompact`、`CommitCompact`、`AbortCompact`、`Reset`、`Snapshot`、`Restore` 在桩状态下返回未实现错误。

## 运行方式

```bash
cd "/mnt/d/CC-领域专项/工作区/batch67-go-4p/batch67-go-infra-mvcc-version-gc"
export GOCACHE=/home/admin/.cache/go-build-4p
gofmt -w .
go build ./...
go vet ./...
go test ./... -count=1 -v
```

桩状态下 15 条用例全部失败（15 FAIL / 0 PASS / 0 SKIP），实现完成后应全部通过。
