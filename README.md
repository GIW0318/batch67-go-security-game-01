# batch67-go-game-render-03

模块路径：`gsb/batch67-go-game-render-03`
包名：`task`
实现文件：`splat_tile_accum.go`
用例目录：`tests/`

## 题面

高斯泼溅在相机靠近时出现翻转的椭圆亮斑，中心已经越过近平面却仍在屏幕上登记；两个中心深度相同的样本逐帧交换顺序，透射率累加后颜色超过入射光，瓦片表满时后到的近样本反被丢掉。

目标：必须在真实运行/采样/压测中复现并定位，只读源码无法判断。目标一：每帧瓦片登记条数与每像素参与样本数的开销，验收阈值单瓦片不超过 4096 条、单像素不超过 32 个样本，超限时只按深度丢弃最远样本且近样本丢失为 0；目标二：逐像素颜色准确率，验收阈值 10 万像素与参考累积的通道误差不超过 1e-4、透射率低于 0.01 即截断且过亮像素为 0，同深度样本在 1000 帧重放中的顺序抖动为 0。同时必须保证并发在线稳定性（无崩溃、死锁、泄漏）与刁钻边界（空值、重复、越界、时序交错）不退化；必须使用终端工具链反复运行、采样、压测与追踪验证，只读源码无法判断。两者相互制约，允许的权衡是按深度提前截断并丢弃最远样本，但不得以牺牲最近样本覆盖或颜色准确率为代价；验收必须同时满足两个阈值，并保证功能正确。

## 运行方式

```bash
go test ./...
```

构建缓存不在只读目录时，可显式指定：

```bash
GOCACHE=/tmp/gocache GOPATH=/tmp/gopath go test ./...
```

## 实现与验收语义

- 相机空间使用 `Right/Up/Forward` 基向量；中心深度小于 `Near` 的样本在建立帧时剔除，不再登记椭圆足迹。
- 投影协方差按 `J * (R * Sigma * R^T) * J^T` 计算，并用 `MinVariance` 正则化，屏幕瓦片按 3-sigma 足迹登记。
- `ResolvePixel(x, y)` 在整数屏幕采样点 `(x, y)` 计算高斯权重，像素索引以左上角为 `(0, 0)`。
- 所有排序使用 `(depth, splat ID)` 全序，避免同深度样本逐帧抖动；瓦片容量和逐像素容量均保留最近的样本。
- 单瓦片登记硬限为 4096 条，单像素参与硬限为 32 个样本。调用方配置更小则遵循配置，更大则截到硬限。
- 像素按前到后顺序累积：`C += T * alpha * color`、`T *= 1-alpha`；`T < TransmittanceCutoff` 时停止并标记 `Truncated`。
- 快照包含 splat 表、帧参数、瓦片表、计数器和帧序号，带 magic/version、SHA-256 校验和；恢复失败不会修改现有状态。

## 压测与追踪

```bash
# 功能、10 万像素参考比对、4096/32 硬限、1000 帧重放和并发压测
GOCACHE=/tmp/gocache GOPATH=/tmp/gopath go test ./... -count=1 -v

# 数据竞争和死锁检测
GOCACHE=/tmp/gocache GOPATH=/tmp/gopath go test -race ./... -count=1

# 10 万像素解析基准
GOCACHE=/tmp/gocache GOPATH=/tmp/gopath go test ./tests -run '^$' \
  -bench '^BenchmarkAcceptanceResolve100kPixels$' -benchmem -count=3
```

本机一次采样结果：10 万像素约 7 ms，`ResolvePixel` 路径 0 分配；最大瓦片 4096 条、最大像素样本 32、1000 帧同深度抖动 0、过亮像素 0。
