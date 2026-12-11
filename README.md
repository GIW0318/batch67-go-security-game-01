# batch69-go-infra-rpc-deadline-budget

调用预算规划器为每次请求登记总预算，并按下游跳点与重试逐次扣减。剩余预算只减不增，跳点与重试各有上限，扣减不得让剩余值变成负数。活动调用数量受限，调用结束或取消后名额释放；全部调用共享同一份扣减统计。

模块路径：`gsb/batch69-go-infra-rpc-deadline-budget`
包名：`task`
实现文件：`rpc_deadline_budget.go`
核心类型：`DeadlinePlanner`
用例目录：`tests/`

## 可观测行为

- 每次跳点与重试都从同一份剩余预算中扣减，剩余值不得回升。
- 扣减超过剩余预算必须被拒绝，预算、跳点与重试计数保持不变。
- 跳点次数与重试次数分别受配置约束，超限请求被拒绝。
- 活动调用总数受限，结束或取消调用后名额可以继续使用。
- 导出的状态重新载入后，剩余预算、跳点与重试计数必须延续。

## 运行方式

```bash
go test ./...
```

测试从模块外部导入实现包：`import impl "gsb/batch69-go-infra-rpc-deadline-budget"`。
