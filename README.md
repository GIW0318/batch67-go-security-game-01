# batch69-go-infra-conntrack-entry-reclaim

连接跟踪表记录每条流量会话的五元组、协议、最近活跃时刻与状态。新流量建立跟踪条目后，后续报文刷新空闲时间；关闭后条目进入终态，超过空闲窗口且未被钉住的条目会被批量回收。表按协议分别计数，并受总条目数与单协议条目数双重约束。

模块路径：`gsb/batch69-go-infra-conntrack-entry-reclaim`
包名：`task`
实现文件：`conntrack_entry_reclaim.go`
核心类型：`ConnTrack`
用例目录：`tests/`

## 可观测行为

- 同一五元组只能存在一条有效跟踪，重复建立必须被拒绝。
- 已关闭的条目不得再被刷新，已回收的条目不得因迟到报文复活。
- 回收只处理超过空闲窗口且未被钉住的条目，活跃条目与钉住条目保持不变。
- 总条目数与单协议条目数同时生效，回收释放名额后可以继续建立。
- 导出的状态重新载入后，五元组索引、协议计数与活跃时刻必须延续。

## 运行方式

```bash
go test ./...
```

测试从模块外部导入实现包：`import impl "gsb/batch69-go-infra-conntrack-entry-reclaim"`。
