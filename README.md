# batch67-go-game-crafting-recipe-cache

- 模块路径：`gsb/batch67-go-game-crafting-recipe-cache`
- 包名：`task`
- 实现文件：`crafting_recipe_cache.go`
- 核心类型：`CraftingRecipeCache`
- 用例目录：`tests/`

## 机制

制作配方缓存把配方定义、热度、版本与制作订单的材料预占放在同一份缓存记录、同一份代际和同一份材料额度里。每份配方记录编号、工作站、单位材料消耗、热度、状态、版本、登记顺序与登记代际；配方登记后处于缓存态，热度由命中累加，改价会推进版本但不动已经存在的预占。订单记录编号、配方、玩家、份数、预占材料、状态、到期日、登记顺序与登记代际；下单会按份数乘以单位消耗从共享材料额度里预占材料，制作只允许发生一次，交付关闭制作完成的订单，取消只允许发生在预占态并把材料退回共享额度。

淘汰按预算逐轮推进，每轮只翻看上限内的缓存配方，把热度低于阈值的冷配方转为淘汰态并保留热门配方；到期回收同样按预算逐轮推进，把超过保留期的预占订单转为过期态并退回材料。整理只清理已淘汰的配方与终态订单，缓存中的配方、预占或制作完成的订单、材料用量与登记顺序必须原样保留。配置变更会推进缓存代际，合法快照恢复到新实例后，配方、版本、热度、订单、材料额度、代际与计数都能继续推进。

## 两个目标

目标一：同一份订单只能被结算一次，同一份配方只能登记一次；下单、制作、交付、取消、淘汰与整理之后，材料额度、订单状态、配方热度与登记顺序必须对得上；空标识、重复登记、重复下单、未知配方、越界份数、材料不足与回退日期必须被拒绝且不改变现有记录。

目标二：配方记录达到五万份时，单次查询、单次下单与单次制作的 p99 不高于五毫秒，常驻内存不高于六十四兆，单次查询的候选比较不超过八次；每轮淘汰与每轮回收最多翻看三十二条记录，记录继续增加也不得抬高单次开销。两个目标互相制约，不得为达成一个牺牲另一个。

## 对外方法

构造函数返回可用对象。`Config`、`Day`、`Generation`、`Recipe`、`Recipes`、`Popular`、`Order`、`PlayerOrders`、`Pending`、`MaterialLeft`、`MaterialUsed`、`Stats` 只读当前状态；`Configure`、`AdvanceDay`、`Register`、`Revise`、`Drop`、`Touch`、`Evict`、`Compact`、`Place`、`Craft`、`Deliver`、`Cancel`、`Reclaim`、`Snapshot`、`Restore` 在桩状态下返回未实现错误。

## 运行方式

```bash
cd "/mnt/d/CC-领域专项/工作区/batch67-go-3p/batch67-go-game-crafting-recipe-cache"
export GOCACHE=/home/admin/.cache/go-build-2p
gofmt -w .
go build ./...
go vet ./...
go test ./... -count=1 -v
```

桩状态下 15 条用例全部失败（15 FAIL / 0 PASS / 0 SKIP），实现完成后应全部通过。
