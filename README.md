# batch67-go-infra-retention-enforcement

- 模块路径：`gsb/batch67-go-infra-retention-enforcement`
- 包名：`task`
- 实现文件：`retention_enforcement.go`
- 核心类型：`RetentionEnforcer`
- 用例目录：`tests/`

## 题面

保留代数从六收到二时，配置入口直接报错，分区停在原处，过期判断还按老的代数走；收小之后本该过期的分区仍然报未到期，显式删除也被一并挡回去。冻结一个分区之后，清理批次把它算进删除数里，残留分片数却一块没少，删除批次与保留水位对不上。取过分区清单之后改掉其中一项再查，剩余分区跟着清单一起变，分区表却没有留下任何变更记录。五万个分区并存时，一次删除与一次分区查询从不足一毫秒涨到几十毫秒，常驻内存翻倍，单轮删除检查的分区数随总量上涨。

目标：让保留水位、冻结标记与删除批次始终共用同一份事实，并能互相核对。目标一：保留代数收缩必须被接受，收缩之后的水位与到期判断必须按新代数重判；冻结分区上的删除一律拒绝，未到期分区上的删除也必须拒绝；自产快照必须被恢复路径接受且既有分区、冻结标记与水位不得丢失；清理批次删除的分片数不得超出配置，删除数与残留分片数必须与水位逐项对得上，分区清单不得被调用方改写。目标二：五万个分区并存时，一次删除与一次分区查询的 p99 不高于五毫秒，常驻内存不高于六十四兆，单轮删除检查的分区数不超过三十二个；每批最多删除配置给定的分片数，分区继续增加也不得抬高单次开销。功能与预算必须一起兑现，缺一边不能交付。。

## 机制

保留执行器把分区表、插入代数、保留水位、冻结标记与待确认删除放在同一份状态里。每次插入分配下一个插入代数；水位由最新插入代数与保留代数推出，插入代数低于水位的分区才算过期。清理按插入顺序与分片预算删除过期且未冻结的分区，冻结或仍在保留期内的分区计为保留；显式删除只接受过期且未冻结的分区。两段式删除在准备时记录分区插入代数与当前代际，确认时按当前水位与冻结标记重判。快照带分区表、插入代数、水位、冻结标记与计数，恢复整份替换。

## 对外方法

构造函数返回可用对象。`Config`、`Generation`、`Retention`、`Watermark`、`PartitionCount`、`ShardCount`、`FrozenCount`、`Remaining`、`PendingDeletes`、`Partition`、`Partitions`、`PartitionIDs`、`PartitionView`、`Stats`、`Audit` 只读当前状态；`Configure`、`Put`、`Freeze`、`Delete`、`BeginDelete`、`CommitDelete`、`AbortDelete`、`Expire`、`Snapshot`、`Restore` 在桩状态下返回未实现错误。

## 运行方式

```bash
cd "/mnt/d/CC-领域专项/工作区/batch67-go-4p/batch67-go-infra-retention-enforcement"
export GOCACHE=/home/admin/.cache/go-build-4p
gofmt -w .
go build ./...
go vet ./...
go test ./... -count=1 -v
```

桩状态下 15 条用例全部失败（15 FAIL / 0 PASS / 0 SKIP），实现完成后应全部通过。
