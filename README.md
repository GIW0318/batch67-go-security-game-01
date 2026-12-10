# batch67-go-security-oauth-client-registry

- 模块路径：`gsb/batch67-go-security-oauth-client-registry`
- 包名：`task`
- 实现文件：`oauth_client_registry.go`
- 核心类型：`OAuthClientRegistry`
- 用例目录：`tests/`

## 题面

客户端登记到第六个之后把登记上限收到四，配置入口当场报错，要求先删掉两名客户端才能继续；按这个上限导出的快照，用同一个实例的恢复入口导入也被拒，恢复后密钥环与回调地址索引还会少一截。同一个客户端标识重复登记时虽然回了拒绝，原有回调地址却已经被换成新提交的一批，旧地址再查不到人；客户端停用之后按回调地址仍能查到它，按活动状态取名单却已经不在里面。几万个客户端与密钥并存时，一次登记与一次按回调地址取名单从不足一毫秒涨到几十毫秒，常驻内存翻了一倍以上。

目标：让登记、停用、密钥轮换、配额收缩与快照恢复始终共用同一份客户端事实，并能互相核对。目标一：上限收缩到现有登记数以下时必须被接受，已登记客户端、密钥与回调地址不得丢失；自身产生的快照必须能被自身的恢复入口接受，恢复后客户端表、密钥环与回调地址索引逐项一致；重复登记、重复回调地址、超出上限、未知客户端、已撤销密钥与已停用客户端一律拒绝，且现有索引、计数与代际不变。目标二：五万个客户端与密钥并存时，一次登记与一次按回调地址取名单的 p99 压在五毫秒以内，常驻内存压在六十四兆以内，单次查询比较的客户端不超过三十二个；每轮清理最多处理配置给定的密钥条数，条目再多也不得抬高单轮开销。两项目标彼此咬合，验收时两套阈值同时兑现才算完成，单看一边不作数。

## 机制

客户端注册表把客户端表、每个客户端的密钥环与回调地址索引放在同一份修订号和同一个代际里。登记写入客户端、初始密钥与全部回调地址；登记与公开查询共用这两张索引。密钥轮换把新密钥置为活动、旧活动密钥置为被取代，密钥环按配置容量从旧到新裁剪。两段式轮换先取计划再提交，计划记录提交时观察到的轮换序号，只允许提交一次。停用把客户端移出活动索引，但保留其材料供审计。撤销把单个密钥置为不可用，压缩按每轮预算移除已撤销的密钥并推进代际。配额收缩允许上限低于现有条目数，只约束后续登记、添加回调地址与轮换。整个实例可整体保存与恢复，快照对调用方不透明。

## 对外方法

构造函数返回可用对象。`Config`、`Generation`、`Stats`、`ClientCount`、`ActiveCount`、`Client`、`Clients`、`Secret`、`Secrets`、`ClientsByRedirect`、`ClientsByState`、`SecretPending`、`PendingRotations` 只读当前状态；`Register`、`Disable`、`AddRedirect`、`RemoveRedirect`、`RotateSecret`、`BeginRotation`、`CommitRotation`、`AbortRotation`、`RevokeSecret`、`VerifySecret`、`Compact`、`Configure`、`Snapshot`、`Restore` 在桩状态下返回未实现错误。

## 运行方式

```bash
cd "/mnt/d/CC-领域专项/工作区/batch67-go-4p/batch67-go-security-oauth-client-registry"
export GOCACHE=/home/admin/.cache/verify-oa
gofmt -w .
go build ./...
go vet ./...
go test ./... -count=1 -v
```

桩状态下 15 条用例全部失败（15 FAIL / 0 PASS / 0 SKIP），实现完成后应全部通过。
