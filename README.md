# batch67-go-game-skill-cooldown-ledger

本批按 15 条测试模板。

- 模块路径：`gsb/batch67-go-game-skill-cooldown-ledger`
- 包名：`task`
- 实现文件：`skill_cooldown_ledger.go`
- 核心类型：`SkillCooldownLedger`
- 用例目录：`tests/`

## 题目

游戏技能冷却账本。每个技能登记自己的充能上限与恢复间隔，账本维护一个只前进的时钟。使用技能消耗一层充能；充能按恢复间隔逐档回补，回补到该技能上限后不再增加。进程重启、接管或从检查点继续之后，尚未回补完的冷却必须保持原样，已经消耗的层数不得凭空恢复。同一技能被并发使用时，成功次数不得超过操作前的剩余层数。

## 两个目标

目标一：重启后仍在冷却的技能不得提前可用，并发使用同一技能不得超扣充能，空白身份、重复登记、未知技能与超限技能表都必须被拒绝且不改变现有账本；每次装回只接受完整可读的内容，拒绝时账本逐项不变。

目标二：技能表容纳八千一百九十二个技能时，每次可用性判断不超过三十二次条目比较，单次业务调用不超过一次内存分配。两个目标互相制约，不得为达成一个牺牲另一个。

## 行为要求

1. 登记：技能身份非空且不重复；单技能充能上限为正且不超过配置上限；恢复间隔为正，为零时沿用配置默认值；技能表不得超过容量。
2. 使用：只有剩余层数为正的技能可以使用；成功一次恰好消耗一层，并给出下一次回补的时点；没有层数时返回无可用充能，且不改变层数。
3. 回补：只按已经完整经过的恢复间隔回补，回补到该技能上限即停止；不同技能的恢复间隔互不影响；时钟不得回退。
4. 查询：可用性判断必须结算到当前时钟，但不能为了一个技能遍历整张表；统计中记录本次判断检查的条目数。
5. 重启：装回后的可见行为必须与重启前连续服务时一致，账本代际前进一步。
6. 并发：同一技能的并发使用只能有与剩余层数相同数量的成功；不同技能之间互不干扰。
7. 快照：内容不透明；空、截断或无法解析的内容整次拒绝，拒绝时现有技能、时钟与计数逐项不变。

## 导出接口

```go
NewSkillCooldownLedger(cfg CooldownConfig) *SkillCooldownLedger
Config() CooldownConfig
Configure(cfg CooldownConfig) error
NowTick() uint64
AdvanceTo(tick uint64) error
RegisterSkill(spec SkillSpec) error
RemoveSkill(skillID string) error
Use(skillID string) (SkillStatus, error)
Ready(skillID string) (SkillStatus, error)
Lookup(skillID string) (SkillStatus, bool)
Stats() CooldownStats
Generation() uint64
Snapshot() ([]byte, error)
Restore(data []byte) error
```

业务方法在桩状态下全部返回 `errNotImplemented`；构造函数返回可用账本，只读方法返回当前字段或零值。

## 运行

```bash
cd "/mnt/d/CC-领域专项/工作区/batch67-go-2p/batch67-go-game-skill-cooldown-ledger"
export GOCACHE=/home/admin/.cache/go-build-2p
gofmt -w .
go build ./...
go vet ./...
go test ./... -count=1 -v
```

桩状态下 15 条用例全部失败（15 FAIL / 0 PASS / 0 SKIP）。
