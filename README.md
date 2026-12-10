# batch67-go-security-visitor-badge-pool

- 模块路径：`gsb/batch67-go-security-visitor-badge-pool`
- 包名：`task`
- 实现文件：`visitor_badge_pool.go`
- 核心类型：`VisitorBadgePool`
- 用例目录：`tests/`

## 题面

访客徽章池上限从六十四收到二十四之后，配置入口把新上限退回来，要求先收回多出来的徽章。按收缩后的上限生成的状态副本，用系统自身的恢复入口接收时被判定不可用，接收后四十个已借出徽章与访客的对应关系丢了一半。恢复一份较早的状态副本之后，早已离场的访客又占着徽章，可用数与归还数一直对不上。两位访客各借了一枚徽章，查看其中一位名下的徽章时，另一位名下的徽章也出现在名单里，持有人数与借出数对不上。访客从几百人涨到五万人时，一次借出与一次按访客取徽章从不足一毫秒涨到几十毫秒，常驻内存翻了一倍以上。

目标：让徽章、访客、持有人索引与回收清理始终共用同一份借还事实，并能互相核对。目标一：当徽章池上限低于现有徽章数时，配置入口必须接受收缩，存量徽章与访客对应关系不得丢失；自身产生的状态副本必须能被自身的恢复入口接受，恢复后徽章表、访客表、持有人索引与借出状态逐项一致，已离场或已归还的访客不得重新占着徽章；未归还不得再借、已借出的徽章不得借给第二位访客、归还必须由持有人发起，重复访客、未知访客、未知徽章与超出徽章池、单主机名额与未知票据一律拒绝，拒绝不改变徽章、访客、修订号与代际；借出、归还、离场、清理与查询之后，剩余徽章的持有人、借出轮次、可用数与访客人数必须逐项对得上。目标二：五万访客并存时，一次发放与一次按访客取徽章的 p99 压在五毫秒以内，常驻内存压在六十四兆以内，单次按访客取徽章比较的条目不超过三十二条；每轮回收最多处理配置给定的访客数，访客再多也不得抬高一轮回收的开销。两个方向互为约束，验收时不得以牺牲一侧的长尾或内存去换另一侧的正确性。

## 机制

访客徽章池把徽章表、访客名册、按访客索引与按主机索引放在同一份状态、同一个修订号和同一个代际里。访客登记时占用主机名额，借出时一枚徽章只能对应一位访客、一位访客同时只能持有一枚徽章，归还把徽章放回可用并清理持有人索引；离场把访客置为关闭并收回其徽章。访客名册与徽章状态分开维护：状态副本只带徽章、轮次、修订号与计数，恢复时按当前访客名册复核，已注销或已归还的持有人不会复活。轮次推进后超过期限的访客由预算回收关闭并收回徽章。池子还提供两段式借出：第一阶段只校验并记录观察到的代际，第二阶段复核后落地，撤销不落地。

## 对外方法

构造函数返回可用对象。`Config`、`Generation`、`Revision`、`Round`、`Stats`、`BadgeCount`、`VisitorCount`、`ActiveVisitors`、`CheckedOutCount`、`AvailableCount`、`PendingTickets`、`ResidentBytes`、`Badge`、`Badges`、`Visitor`、`Visitors`、`BadgesFor`、`Holder`、`HostBadges`、`Ticket` 只读当前状态；`Configure`、`RegisterVisitor`、`RetireVisitor`、`Checkout`、`BeginCheckout`、`CommitCheckout`、`AbortCheckout`、`Return`、`ReturnAll`、`AdvanceRound`、`Seal`、`Audit`、`Snapshot`、`Restore` 在桩状态下返回未实现错误。

## 运行方式

```bash
cd "/mnt/d/CC-领域专项/工作区/batch67-go-4p/batch67-go-security-visitor-badge-pool"
export GOCACHE=/home/admin/.cache/verify-vbp
gofmt -w .
go build ./...
go vet ./...
go test ./... -count=1 -v
```

桩状态下 15 条用例全部失败（15 FAIL / 0 PASS / 0 SKIP），实现完成后应全部通过。
