# batch67-go-security-device-enrollment-quota

- 模块路径：`gsb/batch67-go-security-device-enrollment-quota`
- 包名：`task`
- 实现文件：`device_enrollment_quota.go`
- 核心类型：`DeviceEnrollmentLedger`
- 用例目录：`tests/`

## 题面

终端登记上限从三十二收到十二之后，配置入口直接把新的上限退回来，要求先把多出来的终端解绑。按收缩后的上限生成的状态副本，用系统自身的恢复入口接收时被判定不可用，接收后终端与用户的对应关系也少了一截。同一枚指纹对应的终端解绑之后，再用这枚指纹登记另一台终端，却被判定为指纹重复，这枚指纹一直占着名额。两位用户各登记了一台终端，查看其中一位名下的终端名单时，另一位名下的终端也出现在里面，名单人数与登记数对不上。终端从几百台涨到五万台时，一次登记与一次按用户取名单从不足一毫秒涨到几十毫秒，常驻内存翻了一倍以上。

目标：让终端、用户归属、姿态证据与配额收缩始终共用同一份登记事实，并能互相核对。目标一：上限收缩到现有登记数以下时，配置入口必须照常接受，存量终端、用户绑定与指纹不得丢失；自身产生的状态副本必须能被自身的恢复入口接受，恢复后终端表、用户表、指纹索引与证据逐项一致，解绑必须释放指纹占用，新增登记按新上限判定；空标识、重复终端、同一用户重复登记、超出一位用户的登记名额、超出终端总额、对未知终端补证据、重复证据与未知票据一律拒绝，拒绝不改变终端、用户、证据、修订号与代际；登记、改绑、解绑、补证据、清理与查询之后，剩余终端的归属、证据轮次、指纹占用与人数必须逐项对得上。目标二：五万台终端并存时，一次登记与一次按用户取名单的 p99 压在五毫秒以内，常驻内存压在六十四兆以内，单次按用户取名单比较的终端不超过三十二台；每轮证据清理最多处理配置给定的条数，终端再多也不得抬高一轮清理的开销。两项目标彼此咬合，验收时两套阈值必须同时达标，不能靠放松一方去换取另一方的好看数字。

## 机制

终端登记账本把终端表、用户归属索引、指纹索引与姿态证据放在同一份状态、同一个修订号和同一个代际里。登记一台终端时同时占用设备名额与用户名额，指纹在账本内只能绑定一台终端；改绑把终端从一位用户移到另一位用户，两个用户索引同步更新；解绑移除终端、证据、用户归属与指纹占用。姿态证据按轮次记录，轮次推进后过旧的证据不再计入合规判定，预算清理每轮只处理配置给定的条数。整个账本可整体导出与恢复，恢复按存储内容重建用户索引与指纹索引，收缩后的上限只约束后续登记。账本还提供两段式登记：第一阶段只校验并记录观察到的代际，第二阶段复核后落地，撤销不落地。

## 对外方法

构造函数返回可用对象。`Config`、`Generation`、`Revision`、`Round`、`Stats`、`DeviceCount`、`UserCount`、`EvidenceCount`、`StaleEvidence`、`PendingTickets`、`ResidentBytes`、`Device`、`Devices`、`DevicesByUser`、`UserOf`、`Evidence`、`Ticket` 只读当前状态；`Configure`、`Enroll`、`BeginEnroll`、`CommitEnroll`、`AbortEnroll`、`Rebind`、`Unenroll`、`AttachEvidence`、`EvaluatePosture`、`AdvanceRound`、`Sweep`、`Audit`、`Snapshot`、`Restore` 在桩状态下返回未实现错误。

## 运行方式

```bash
cd "/mnt/d/CC-领域专项/工作区/batch67-go-4p/batch67-go-security-device-enrollment-quota"
export GOCACHE=/home/admin/.cache/verify-deq
gofmt -w .
go build ./...
go vet ./...
go test ./... -count=1 -v
```

桩状态下 15 条用例全部失败（15 FAIL / 0 PASS / 0 SKIP），实现完成后应全部通过。
