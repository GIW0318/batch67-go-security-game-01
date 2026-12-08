# batch67-go-game-dev-01

模块路径：`gsb/batch67-go-game-dev-01`
包名：`task`
实现文件：`jump_intent_buffer.go`
用例目录：`tests/`

## 题面

跳跃输入缓冲在落地前两帧已经收到请求，落地当帧却没有起跳，缓冲剩余帧与离缘宽限计数还一起被清零；按住跳跃进入上升段后提前松开，上升速度也不按切断系数下降。空中二段跳后离缘宽限被重新打开，落地时二段跳次数没有归位，眩晕状态下提交的请求反而被留到解除后补发，同一段录像重放时结果还随提交顺序变化。

目标：必须在真实运行/采样/压测中复现并定位，只读源码无法判断。目标一：落地起跳响应延迟，验收阈值 落地当帧消费缓冲、延迟 0 帧，缓冲有效期不超过 4 帧；目标二：无效请求拒绝精度，验收阈值 1 万次混合请求中窗口外误起跳 0 次、眩晕与攀爬请求补发 0 次、二段跳超限 0 次。同时必须保证并发在线稳定性（无崩溃、死锁、泄漏）与刁钻边界（空值、重复、越界、时序交错）不退化；必须使用终端工具链反复运行、采样、压测与追踪验证，只读源码无法判断。两者相互制约，允许的权衡是在上限内延长缓冲换取容错，但不得以牺牲任一目标为代价，也不得延长离缘宽限或放宽拒绝条件；验收必须同时满足两个阈值，并保证功能正确。

## 运行方式

```bash
go test ./...
```

## 验收与复现

```bash
bash scripts/verify_jump.sh
bash scripts/run_mutation_checks.sh
go test . -run '^TestMixedRequestAcceptanceTenThousand$' -count=1 -v
go test -race ./... -count=1
go run ./cmd/jumpverify trace -out /tmp/jump-trace.jsonl
go run ./cmd/jumpverify pressure -n 1000000
```

严格目标一配置使用 `BufferFrames: 4`，并断言落地帧（脚本中的第 9 帧）同帧消费两帧前的缓冲、速度恢复为 `JumpImpulse` 且缓冲/宽限清零。目标二的固定种子 10,000 次混合负载断言 `OutsideWindowJumps=0`、`ForbiddenDeferred=0`、`AirOverLimit=0`；另有 20 个种子、公开 `BufferFrames: 6` 兼容负载、50 轮 race 并发和六组缺陷变异对照。
