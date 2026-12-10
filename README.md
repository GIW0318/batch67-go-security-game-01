# batch67-go-game-mail-attachment-ledger

- 模块路径：`gsb/batch67-go-game-mail-attachment-ledger`
- 包名：`task`
- 实现文件：`mail_attachment_ledger.go`
- 核心类型：`MailAttachmentLedger`
- 用例目录：`tests/`

## 机制

邮件附件账本把逐封邮件的附件计数、领取状态、到期日与收件人邮箱索引放在同一份邮件记录、同一份代际和同一份清理预算里。每封邮件记录编号、寄件人、收件人、附件数、状态、寄出日、到期日、登记顺序与登记代际；邮件先以未读态存在，打开后变为已读，领取会把附件一次性交给收件人并留下领取标记，已领取与已过期的邮件可以删除。收件人邮箱有独立容量，未读、已读与已领取的邮件都占用邮箱名额，已过期与已删除的邮件不再占用。

到期清理按预算逐轮推进，每轮只翻看上限内的邮件记录，把到期邮件转为过期态，并把从未领取的附件退回寄件人；已领取的附件不再退回。整理只清理已过期的邮件记录与邮箱链接，未读、已读与已领取的邮件、发送顺序、邮箱人数与附件待领数必须原样保留。配置变更会推进账本代际，合法快照恢复到新实例后，邮件、领取状态、邮箱容量、清理预算、代际与计数都能继续推进。

## 两个目标

目标一：同一封邮件的附件只能被领取一次，同一份邮件只能被打开一次；发送、打开、领取、删除、过期清理与整理之后，邮箱人数、未读数、待领附件数与发送顺序必须对得上；空标识、重复邮件、未知邮件、未读即领取、已领取再领取、邮箱已满、附件越界与回退日期必须被拒绝且不改变现有记录。

目标二：邮件达到五万封时，单次领取、单次过期清理与单次邮箱查询的 p99 不高于五毫秒，常驻内存不高于六十四兆，单次查询的候选比较不超过八次；每轮过期清理最多翻看三十二条记录，记录继续增加也不得抬高单次开销。两个目标互相制约，不得为达成一个牺牲另一个。

## 对外方法

构造函数返回可用对象。`Config`、`Day`、`Generation`、`Mail`、`Mailbox`、`MailboxCount`、`Unread`、`PendingAttachments`、`SenderMails`、`MailboxStats`、`Stats` 只读当前状态；`Configure`、`AdvanceDay`、`Send`、`Open`、`Claim`、`Delete`、`Expire`、`Compact`、`Snapshot`、`Restore` 在桩状态下返回未实现错误。

## 运行方式

```bash
cd "/mnt/d/CC-领域专项/工作区/batch67-go-3p/batch67-go-game-mail-attachment-ledger"
export GOCACHE=/home/admin/.cache/go-build-2p
gofmt -w .
go build ./...
go vet ./...
go test ./... -count=1 -v
```

桩状态下 15 条用例全部失败（15 FAIL / 0 PASS / 0 SKIP），实现完成后应全部通过。
