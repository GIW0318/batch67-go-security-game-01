# batch67-go-security-password-change-session-revoke

- 模块路径：`gsb/batch67-go-security-password-change-session-revoke`
- 包名：`task`
- 实现文件：`password_change_session_revoke.go`
- 核心类型：`SessionGate`
- 用例目录：`tests/`

## 题面

同一账户登录到第六个设备后把每账户会话上限收到四，配置入口直接拒绝，要求先踢掉两个设备；按收缩后的上限导出的快照，用自身的恢复入口导入也被拒，恢复后活动会话与吊销名单对不上。同一账户连续改两次密码时，第二次仍旧按满额记一遍吊销，吊销计数多出一倍，吊销名单里同一批令牌被记了两遍；先取一份吊销计划、期间又有新设备登录，计划提交后新设备仍然能用旧令牌继续刷新。几万个账户与会话并存时，一次登录与一次按账户取会话从不足一毫秒涨到几十毫秒，常驻内存翻了一倍以上。

目标：让登录、令牌轮换、会话校验、改密吊销、配额收缩与快照恢复始终共用同一份会话事实，并能互相核对。目标一：每账户会话上限收缩到当前活动数以下时必须被接受，活动会话与吊销名单不得丢失；自身产生的快照必须能被自身的恢复入口接受，恢复后活动会话、吊销索引与账户代际逐项一致，新增登录按新上限拒绝；重复设备、超出会话上限、超出账户上限、未知令牌、错误设备、过期令牌、已注销会话与重复吊销一律拒绝，且现有会话、令牌、吊销索引、代际与计数不变。目标二：五万个账户与会话并存时，一次登录与一次按账户取会话的 p99 压在五毫秒以内，常驻内存压在六十四兆以内，单次查询比较的会话不超过三十二个；每轮整理最多处理配置给定的会话数，条目再多也不得抬高单轮开销。两项目标彼此咬合，验收时功能与预算同时生效，拆开单看没有意义。

## 机制

会话闸门把账户代际、逐设备会话表、刷新令牌表与吊销索引放在同一个代际和同一个修订号里。登录为设备开一条活动会话并签发一条带寿命的刷新令牌；刷新轮换令牌并扣减寿命，旧令牌转为已轮换。改密把该账户此刻所有活动会话转入已吊销、把每条活动令牌记入吊销索引一次，并把账户代际推进一格；再次改密时已经没有活动会话，吊销计数必须为零，吊销索引不得重复记录。两段式改密先记录账户代际，提交时若代际已变则拒绝，否则吊销提交时刻的全部活动会话，包括计划开始之后才登录的设备。整理按预算移除已吊销的会话墓碑，但保留吊销索引中的令牌标识。配额收缩允许会话上限低于当前活动数，只约束后续登录。整个实例可整体保存与恢复，快照对调用方不透明。

## 对外方法

构造函数返回可用对象。`Config`、`Generation`、`Stats`、`UserCount`、`SessionCount`、`ActiveSessions`、`Sessions`、`Session`、`Token`、`Tokens`、`Epoch`、`RevokedTokens`、`RevokedSessions`、`PendingRevocations` 只读当前状态；`Login`、`Refresh`、`Validate`、`Logout`、`RevokeSession`、`ChangePassword`、`BeginPasswordChange`、`CommitPasswordChange`、`AbortPasswordChange`、`Compact`、`Configure`、`Snapshot`、`Restore`、`Audit` 在桩状态下返回未实现错误。

## 运行方式

```bash
cd "/mnt/d/CC-领域专项/工作区/batch67-go-4p/batch67-go-security-password-change-session-revoke"
export GOCACHE=/home/admin/.cache/verify-pw
gofmt -w .
go build ./...
go vet ./...
go test ./... -count=1 -v
```

桩状态下 15 条用例全部失败（15 FAIL / 0 PASS / 0 SKIP），实现完成后应全部通过。
