# batch67-go-game-instance-shard-assignment

- 模块路径：`gsb/batch67-go-game-instance-shard-assignment`
- 包名：`task`
- 实现文件：`shard_assignment.go`
- 核心类型：`ShardAssignmentLedger`
- 用例目录：`tests/`

## 机制

分片实例账本把分片表、逐玩家席位凭据、席位总量与代次放在同一份状态、同一个修订号与同一个代际里。分片按标识登记座位容量并从席位总量里划走对应额度；玩家分配到一个分片后拿到一份席位凭据，凭据记下分片代次、签发序号与续期次数。续期必须对照凭据所属分片的当下代次，退席释放座位，换手把玩家挪到另一片并重新签发凭据。再分片把一个分片整体分流到后继分片：后继分片代次加一，源分片退役并腾出席位，原本挂在上面的玩家各拿一份新代次的新凭据，旧凭据留在凭据表里但转为作废，既不能再续期也不能再用于退席。退役的分片把座位还回席位总量，已退役的分片不再出现在分片名单里，也不再接受分配。分片表与玩家表互为镜像：占用数、玩家名单、凭据总数与代次必须逐项对上，核对口负责把两张表对账。整个实例可整体接出与接回，快照对调用方不透明。

## 两个目标

目标：让分片表、玩家席位与代际始终共用同一份分流事实，并能互相核对。目标一：分流推进代际之后，旧代次的凭据不得再续期、不得用于退席，玩家必须落到后继分片且只出现一次；腾空与换手之后，分片容量与玩家名单必须逐项对得上，满员与否以名单为准；空标识、未知分片、重复分配、满员、超出席位总量与超出续期上限一律拒绝且不改变现有分配；整份状态换个实例接回来之后，凭据代次、容量与名单必须与接出时逐项一致。目标二：五万份凭据并存时，一次按分片取名单与一次续期的 p99 压在五毫秒以内，常驻内存压在六十四兆以内，单次判断比较的分片与凭据不超过三十二条。两条验收线必须一起过，拆开单看没有意义。。

## 对外方法

构造函数返回可用对象。`Config`、`Generation`、`Revision`、`Stats`、`Shard`、`Shards`、`Capacity`、`Allocated`、`Available`、`Lease`、`Player`、`ShardOf`、`Players`、`Leases` 只读当前状态；`Configure`、`AddShard`、`ResizeShard`、`RemoveShard`、`Reshard`、`Assign`、`Move`、`Renew`、`Release`、`Validate`、`Snapshot`、`Restore` 在桩状态下返回未实现错误。

## 运行方式

```bash
cd "/mnt/d/CC-领域专项/工作区/batch67-go-4p/batch67-go-game-instance-shard-assignment"
export GOCACHE=/home/admin/.cache/go-build-4p
gofmt -w .
go build ./...
go vet ./...
go test ./... -count=1 -v
```

桩状态下 15 条用例全部失败（15 FAIL / 0 PASS / 0 SKIP），实现完成后应全部通过。
