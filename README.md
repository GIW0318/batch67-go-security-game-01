# batch67-go-infra-extent-bitmap-alloc

- 模块路径：`gsb/batch67-go-infra-extent-bitmap-alloc`
- 包名：`task`
- 实现文件：`extent_bitmap_alloc.go`
- 核心类型：`ExtentBitmapAllocator`
- 用例目录：`tests/`

## 题面

分配检查通过之后卷被重挂载，随后提交分配仍然成功，新卷代际上凭空多出一段归旧代际的块，位图与卷清单对不上。重挂载之后，旧代际句柄照样能分配和释放，释放把新代际刚分配的块清掉，同一段块被两个归属重复认领。位图视图被调用方一改，账里的位图跟着变，已用块数与卷清单、与位图归属都不一致。四万条卷与块记录并存时，一次分配与一次位图查看从不足一毫秒涨到几十毫秒，常驻内存翻倍，单轮整理检查的卷数随总量上涨。

目标：让共享位图、块归属与卷清单始终共用同一份事实，并能互相核对。目标一：分配检查之后卷代际发生变化的，提交分配必须拒绝且不占任何块；旧卷代际句柄上的分配与释放一律拒绝；位图视图不得被调用方改写，恢复之后位图归属与卷清单必须逐项一致。目标二：五万条卷与块记录并存时，一次分配与一次位图查看的 p99 不高于五毫秒，常驻内存不高于六十四兆，单轮整理检查的卷不超过三十二个；每轮整理最多处理配置给定的卷数，记录继续增加也不得抬高单次开销。两项目标彼此制约，验收同时看两套阈值必须一起兑现，缺一边不能交付。

## 机制

extent 位图分配器把共享块位图、块归属行、卷表、准备分配表与代际放在同一份状态里。挂载登记卷并给出代际；重挂载抬高卷代际并让旧句柄失效；分配在最低的连续空闲段上标记归属并登记 extent；两段式分配在准备阶段只记下卷代际与候选段，提交时按当前卷代际与当前位图重判。按偏移释放会同时清位图、归属行与卷内 extent。整理按预算丢弃已卸载且无 extent 的卷。快照带上位图、归属行、卷表与计数；恢复要求归属与卷清单一致。

## 对外方法

构造函数返回可用对象。`Config`、`Generation`、`BlockCount`、`UsedBlocks`、`FreeBlocks`、`VolumeCount`、`Volumes`、`Volume`、`Extents`、`PendingAllocs`、`BitmapStat`、`BitmapView`、`Stats`、`Reconcile` 只读当前状态；`Configure`、`AttachVolume`、`Remount`、`DetachVolume`、`Allocate`、`BeginAlloc`、`CommitAlloc`、`AbortAlloc`、`FreeThrough`、`Compact`、`Reset`、`Snapshot`、`Restore` 在桩状态下返回未实现错误。

## 运行方式

```bash
cd "/mnt/d/CC-领域专项/工作区/batch67-go-4p/batch67-go-infra-extent-bitmap-alloc"
export GOCACHE=/home/admin/.cache/go-build-4p
gofmt -w .
go build ./...
go vet ./...
go test ./... -count=1 -v
```

桩状态下 15 条用例全部失败（15 FAIL / 0 PASS / 0 SKIP），实现完成后应全部通过。
