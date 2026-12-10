# batch67-go-game-raid-attendance-ledger

- 模块路径：`gsb/batch67-go-game-raid-attendance-ledger`
- 包名：`task`
- 实现文件：`raid_attendance_ledger.go`
- 核心类型：`RaidAttendanceLedger`
- 用例目录：`tests/`

## 机制

团本出勤账本把成员登记、团本排期、逐团本出勤记录、成员积分与成员索引放在同一份状态、同一份修订号和同一个代际里。团本按排期顺序编号，登记容量与每次出勤积分，状态依次经过开放、关闭中与已关闭；成员必须登记后才能报名，同一场团本每人只有一条出勤记录，状态依次经过已报名、已签到、已记奖、缺席或已退出。报名占用名额，签到只发生一次并把记录转为已签到，退出只允许在签到之前并释放名额，记奖只对已签到记录发放一次并累加成员积分。关闭按预算逐轮推进，每轮只处理配置上限内的已报名记录并标记缺席，直到没有已报名记录后转为已关闭。按成员查询出勤、按团本查询名单、按状态查询成员共用同一张成员索引；已关闭团本的记录在压缩时整体移除，成员积分与团本记录保留。整个实例可整体保存与恢复，快照对调用方不透明。

## 两个目标

目标一：同一位成员在同一场团本只能签到成功一次、只能记一次出勤，同一份出勤奖励只能发放一次；重复签到、重复发奖、未签到发奖、已退出再签到、未知团本与名额已满必须被拒绝且不改变现有出勤；签到、退出、发奖、关闭、压缩与查询之后，剩余成员的先后顺序、状态、人数与积分必须对得上。

目标二：五万条出勤记录并存时，单次签到、单次关闭与单次索引查询的 p99 不高于五毫秒，常驻内存不高于六十四兆，单次查询检查的条目不超过三十二条；每轮关闭最多处理配置给定的记录，记录继续增加也不得抬高单次开销。两个目标互相制约，不得为达成一个牺牲另一个。

## 对外方法

构造函数返回可用对象。`Config`、`Generation`、`Stats`、`Member`、`Members`、`Raid`、`Raids`、`Attendance`、`MemberAttendance`、`RaidAttendance`、`MembersByStatus`、`MemberCredits` 只读当前状态；`Configure`、`RegisterMember`、`ScheduleRaid`、`Enroll`、`CheckIn`、`Leave`、`Award`、`CloseRaid`、`Compact`、`Snapshot`、`Restore` 在桩状态下返回未实现错误。

## 运行方式

```bash
cd "/mnt/d/CC-领域专项/工作区/batch67-go-3p/batch67-go-game-raid-attendance-ledger"
export GOCACHE=/home/admin/.cache/go-build-2p
gofmt -w .
go build ./...
go vet ./...
go test ./... -count=1 -v
```

桩状态下 15 条用例全部失败（15 FAIL / 0 PASS / 0 SKIP），实现完成后应全部通过。
