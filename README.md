# batch67-go-game-mount-stamina-ledger

- 模块路径：`gsb/batch67-go-game-mount-stamina-ledger`
- 包名：`task`
- 实现文件：`mount_stamina_ledger.go`
- 核心类型：`MountStaminaLedger`
- 用例目录：`tests/`

## 机制

坐骑耐力账与冷却索引共用同一份代际、同一份业主坐骑预算和同一个清理游标。坐骑按登记顺序编号，记录所有者、物种、当前耐力、状态、登记代际与冷却到期代际；登记时耐力置满。冲刺要求坐骑仍活跃、耐力足够且冷却已经结束，判定、扣减耐力、写入冷却与写一条冲刺记录必须同一步生效，成功后冷却到期代际为当前代际加冷却窗口。

恢复按 tick 提升耐力且不超过上限，不会清掉仍在进行的冷却。冷却索引记录尚未结束的冷却并按到期代际排序；代际推进后到期的坐骑重新可冲刺，清理按预算逐轮扫过冷却记录并从中断处继续。退役坐骑保留冲刺记录供查询，但释放业主预算与冷却名额，且不能再冲刺。配置变更推进代际，已有坐骑、冲刺记录与冷却不受影响，低于当前用量的新上限不会驱逐记录。

快照是不透明字节，恢复后坐骑、耐力、冷却、冲刺记录、业主预算、代际与计数必须能继续推进；损坏、截断或空载荷整次拒绝且不改变现有账本。

## 两个目标

目标一：同一匹坐骑的并发冲刺只允许在耐力与冷却都允许时成功一次，耐力扣减、冷却写入与冲刺记录必须一致；空标识、重复坐骑、未知坐骑、已退役坐骑、冷却未结束、耐力不足与非正恢复 tick 的请求全部被拒绝且不改变现有账本；恢复、退役与清理之后剩余耐力、冷却与冲刺记录必须对得上。

目标二：坐骑记录达到五万条时，单次冲刺、单次恢复与每轮冷却清理的 p99 不高于五毫秒，常驻内存不高于六十四兆，单次定位的候选比较不超过八次；每轮清理最多翻看六十四条冷却记录，记录继续增加也不得抬高单次开销；两个目标互相制约，不得为达成一个牺牲另一个。

## 对外方法

构造函数返回可用对象。`Config`、`Generation`、`Mount`、`Mounts`、`MountCount`、`SprintRecord`、`Sprints`、`Stamina`、`Cooldown`、`Cooling`、`ReadyMounts`、`LastSweep`、`OwnerUsage`、`Stats` 只读当前状态；`Configure`、`AdvanceTo`、`RotateGeneration`、`RegisterMount`、`Sprint`、`Regenerate`、`Sweep`、`SetOwnerLimit`、`RetireMount`、`Snapshot`、`Restore` 在桩状态下返回未实现错误。

## 运行方式

```bash
cd "/mnt/d/CC-领域专项/工作区/batch67-go-3p/batch67-go-game-mount-stamina-ledger"
export GOCACHE=/home/admin/.cache/go-build-2p
gofmt -w .
go build ./...
go vet ./...
go test ./... -count=1 -v
```

桩状态下 15 条用例全部失败（15 FAIL / 0 PASS / 0 SKIP），实现完成后应全部通过。
