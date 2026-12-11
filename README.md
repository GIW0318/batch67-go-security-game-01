# batch69-go-infra-proxy-upgrade-tunnel

升级隧道管理器负责协议升级握手：请求先进入待确认状态，接受后转入打开状态并开始双向字节计数。每条隧道与所有打开隧道共享字节额度，关闭或放弃隧道后额度立即归还。空闲打开的隧道会在巡检时被关闭，隧道数量受总容量约束。

模块路径：`gsb/batch69-go-infra-proxy-upgrade-tunnel`
包名：`task`
实现文件：`proxy_upgrade_tunnel.go`
核心类型：`TunnelManager`
用例目录：`tests/`

## 可观测行为

- 请求先进入待确认状态，接受后才允许读写；已关闭隧道不得再接受或读写。
- 每条隧道与全局字节额度同时生效，超限读写必须被拒绝且字节数不变。
- 关闭隧道立即释放全局额度与活动名额，放弃隧道同时从表中移除。
- 空闲巡检只关闭超过窗口的打开隧道，活跃隧道保持不变。
- 导出的状态重新载入后，隧道状态、双向字节与额度用量必须延续。

## 运行方式

```bash
go test ./...
```

测试从模块外部导入实现包：`import impl "gsb/batch69-go-infra-proxy-upgrade-tunnel"`。
