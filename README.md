# batch67-go-game-housing-furniture-index

- 模块路径：`gsb/batch67-go-game-housing-furniture-index`
- 包名：`task`
- 实现文件：`housing_furniture_index.go`
- 核心类型：`HousingFurnitureIndex`
- 用例目录：`tests/`

## 机制

房屋表与家具品种索引共用同一份代际、同一份业主放置预算和同一个清理游标。房屋按登记顺序编号，记录业主、区域、槽位数、已占用槽位、租约到期代际与登记代际；房屋的租约按代际计算，续租把到期代际推到当前代际加租约窗口。家具按全局唯一标识登记，放置时必须落在仍有效的房屋里且房屋还有空槽，占用的槽位取当前最小空位；同一件家具只能存在一次，同一品种的已放置总数受全局上限约束，同一业主名下的已放置总数受业主预算约束。

品种索引按品种维护放置明细与分布房屋数，放置、移除、移动和房屋到期清理都会同时更新房屋占用、品种计数与业主用量。移动只允许在同一业主的房屋之间进行，源槽位释放与目标槽位占用必须一起生效。到期清理按预算逐轮推进，每轮只翻看上限内的房屋记录并从中断处继续，租约到期或更早的房屋整户清退，其全部家具一并释放。整理过程中已经失效的房屋不再挡住新房屋登记。

快照是不透明字节，恢复后房屋、槽位、家具、品种索引、业主预算、代际与计数必须能继续推进；损坏、截断或空载荷整次拒绝且不改变现有索引。

## 两个目标

目标一：同一间房屋的并发放置只允许成功到槽位上限，槽位、品种计数与业主用量必须一致；空标识、未知房屋、重复房屋、重复家具、无效槽位、过期房屋、超品种上限与超业主预算的请求全部被拒绝且不改变现有索引；移动、移除与到期清理之后，剩余家具的槽位、品种统计与业主用量必须对得上。

目标二：家具记录达到五万条时，单次放置、单次移动与每轮到期清理的 p99 不高于五毫秒，常驻内存不高于六十四兆，单次定位的候选比较不超过八次；每轮清理最多翻看六十四条房屋记录，记录继续增加也不得抬高单次开销；两个目标互相制约，不得为达成一个牺牲另一个。

## 对外方法

构造函数返回可用对象。`Config`、`Generation`、`House`、`Houses`、`HouseCount`、`Piece`、`PiecesIn`、`PiecesOfKind`、`KindCount`、`Kinds`、`Occupancy`、`Pending`、`OwnerUsage`、`Stats` 只读当前状态；`Configure`、`RotateGeneration`、`RegisterHouse`、`PlacePiece`、`RemovePiece`、`MovePiece`、`RenewLease`、`ExpireHouse`、`Sweep`、`SetOwnerLimit`、`Snapshot`、`Restore` 在桩状态下返回未实现错误。

## 运行方式

```bash
cd "/mnt/d/CC-领域专项/工作区/batch67-go-3p/batch67-go-game-housing-furniture-index"
export GOCACHE=/home/admin/.cache/go-build-2p
gofmt -w .
go build ./...
go vet ./...
go test ./... -count=1 -v
```

桩状态下 15 条用例全部失败（15 FAIL / 0 PASS / 0 SKIP），实现完成后应全部通过。
