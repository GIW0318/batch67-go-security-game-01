# batch67-go-infra-raft-log-truncate-fence

- 模块路径：`gsb/batch67-go-infra-raft-log-truncate-fence`
- 包名：`task`
- 实现文件：`raft_log_truncate_fence.go`
- 核心类型：`FencedRaftLog`
- 用例目录：`tests/`

## 题面

安装快照并推进任期之后，旧任期的追加仍然落在条目流尾部，旧任期的投票也照记不误，同一任期里两名候选人都拿到了同意。快照点已经推进，条目流里却还留着快照点之前的条目，末序号比实际接续位置多出一截，按快照点往后的连续段对账时出现重复。截断检查之后任期往前推进了一格，提交仍然按检查时的任期把条目流切掉，被截断的条目从此消失。条目到五万条时，装一次快照要几十毫秒，持久化字节翻倍。

目标：让任期栅栏、投票、条目、快照点与截断提交始终共用同一份事实，任何一次任期推进都要重新裁决在途操作。目标一：旧任期的追加与投票一律拒绝，同一任期重复投票被拒；截断检查后任期推进时提交必须整份拒绝且条目流不变；快照点之前的条目不得继续留在条目流里，末序号必须从快照点连续；空批、超批、超长条目、条目容量与字节预算之外必须被拒绝且不改变条目流与计数。目标二：五万条复制条目并存时，一次快照安装的耗时压在五毫秒以内，持久化字节压在六十四兆以内，单轮安装最多裁剪配置给定的条目；条目再多也不得抬高一次安装的开销。两条验收线一起守住，单边好看不算数。

## 机制

带栅栏的复制日志把任期、投票、日志条目、快照点、提交位置与截断凭据放在同一份状态、同一个临界区和同一个代际里。追加与投票在进入临界区时比对任期，旧任期一律拒绝；更高的任期先推进栅栏并清空投票。快照安装把快照点推进到给定序号，并按预算逐轮裁剪快照点之前的条目，末序号始终由快照点加剩余条目数决定。截断分两段：检查时记录当时的任期与序号，提交时重新比对任期，任期推进过就整份拒绝。条目视图按序号递增返回副本，对账从同一份状态取值，因此末序号、快照点与连续段必须相互吻合。整个实例可整体导出与恢复，导出内容对调用方不透明。

## 对外方法

构造函数返回可用对象。`Config`、`Generation`、`Term`、`LastIndex`、`SnapshotIndex`、`SnapshotTerm`、`CommitIndex`、`Leader`、`VotedFor`、`Stats`、`Entry`、`Entries`、`EntryView` 只读当前状态；`Configure`、`Append`、`Vote`、`BecomeLeader`、`Commit`、`BeginTruncate`、`CommitTruncate`、`AbortTruncate`、`InstallSnapshot`、`Verify`、`Snapshot`、`Restore` 在桩状态下返回未实现错误。

## 运行方式

```bash
cd "/mnt/d/CC-领域专项/工作区/batch67-go-4p/batch67-go-infra-raft-log-truncate-fence"
export GOCACHE=/home/admin/.cache/verify-raft
gofmt -w .
go build ./...
go vet ./...
go test ./... -count=1 -v
```

桩状态下 15 条用例全部失败（15 FAIL / 0 PASS / 0 SKIP），实现完成后应全部通过。
