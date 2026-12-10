# batch67-go-infra-snapshot-chain-retention

- 模块路径：`gsb/batch67-go-infra-snapshot-chain-retention`
- 包名：`task`
- 实现文件：`snapshot_chain_retention.go`
- 核心类型：`SnapshotRetentionChain`
- 用例目录：`tests/`

## 题面

按保留两代清理旧快照之后，目录里已经摘掉的旧快照仍能被恢复入口接受，恢复完成后被退役的代又回到可恢复点清单里。目录与链的父子引用对不上：某一代的父代早已被清走，遍历时出现断口，可恢复点数量与快照数量长期不一致。恢复还没提交时又跑了一轮清理，提交仍然成功，并且把清理掉的代写回了目录。快照链长到五万代时，一次清理要几十毫秒，目录常驻元数据随代数线性上涨。

目标：让增量链的父子引用、快照点、可恢复点目录与保留代数始终共用同一份事实，任何一次退役都要把目录与链一起收干净。目标一：已退役代及其父链上的恢复请求一律拒绝，恢复进行中发生退役时提交必须整份拒绝且不改变目录；重复快照、超出快照上限、超长标签与无基代的追加必须被拒绝且不改变链与计数；清理、快照与恢复之后，链长、可恢复点数、保留数与父子引用必须逐项对得上。目标二：五万代并存时，一次清理的 p99 压在五毫秒以内，目录常驻元数据压在六十四兆以内，单轮清理最多检查配置给定的快照点；代数再多也不得抬高一次清理的开销。两条验收线同时生效，拆开单看没有意义。

## 机制

增量快照链把基代、逐代增量、快照点、可恢复点目录、退役记录与操作计数放在同一份状态、同一个临界区和同一个代际里。追加在链尾接一代，快照把当前代标记为可恢复点，清理按保留代数从最旧的可恢复点开始退役，每轮最多检查配置给定的快照点；最早保留点之前的代从链里移除，最早保留点成为新的根。恢复分两段：发起时校验快照仍可恢复且父子链完整，提交时在同一临界区里重新校验，退役发生在两段之间就整份拒绝。目录、链与快照视图都从同一份状态取值，因此链长、可恢复点数与父引用必须相互吻合。整个实例可整体导出与恢复，导出内容对调用方不透明。

## 对外方法

构造函数返回可用对象。`Config`、`Generation`、`RetainLimit`、`Stats`、`Chain`、`Directory`、`Retired`、`SnapshotView`、`ChainEntryOf`、`SnapshotOf` 只读当前状态；`Configure`、`Base`、`Incr`、`Checkpoint`、`Expire`、`BeginRestore`、`CommitRestore`、`AbortRestore`、`Verify`、`Snapshot`、`Restore` 在桩状态下返回未实现错误。

## 运行方式

```bash
cd "/mnt/d/CC-领域专项/工作区/batch67-go-4p/batch67-go-infra-snapshot-chain-retention"
export GOCACHE=/home/admin/.cache/verify-chain
gofmt -w .
go build ./...
go vet ./...
go test ./... -count=1 -v
```

桩状态下 15 条用例全部失败（15 FAIL / 0 PASS / 0 SKIP），实现完成后应全部通过。
