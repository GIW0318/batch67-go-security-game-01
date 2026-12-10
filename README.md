# batch67-go-security-saml-attribute-filter

- 模块路径：`gsb/batch67-go-security-saml-attribute-filter`
- 包名：`task`
- 实现文件：`saml_attribute_filter.go`
- 核心类型：`SAMLAttributeFilter`
- 用例目录：`tests/`

## 机制

SAML 属性过滤把规则定义、属性值判定、断言决策与属性、主体两级索引放在同一份规则表、同一份代际和同一份校验预算里。规则按标识登记属性、允许值集合、允许或拒绝效果与优先级；同一属性内优先级唯一，数字越小越优先，规则修订只推进版本，不回写已经做出的决策。断言按标识只过滤一次，每个属性值在该属性的规则中按优先级找到第一条命中规则：命中的允许规则计入放行，命中的拒绝规则计入拒绝，没有任何规则命中则计入丢弃；断言只有在每个属性值都被允许规则命中时才通过。

属性索引按属性保存优先级顺序的规则，主体索引按主体保存决策顺序；属性规则查询、断言决策查询与主体决策查询都经由这两级索引定位，不逐条翻看整张规则表或决策表。代际推进后，已有属性索引条目标记为旧的构建代际，校验按预算逐轮翻看属性索引条目并重新对齐规则计数与优先级顺序，每轮最多翻看上限内的条目，游标从哪里停下就从哪里继续。合法快照带版本、边界、代际、序号、规则、决策与计数，恢复到新实例后规则、决策、索引与计数都能继续推进。

## 两个目标

目标一：同一断言只能被过滤一次，同一属性内同一优先级只能有一条规则，同一规则只能登记一次；登记、修订、过滤与校验之后规则版本、属性规则数、放行与拒绝计数、主体决策数必须对得上；空标识、空属性、空值、重复值、超值上限、非法效果、非法优先级、重复规则、优先级冲突、未知规则、超属性规则上限、重复断言与超决策上限必须被拒绝且不改变现有记录。

目标二：规则与决策达到十万时，单次登记、单次修订、单次过滤、单次属性规则查询与单轮校验的 p99 不高于两毫秒，常驻内存不高于一百二十八兆，单次过滤与属性规则查询的候选比较不超过八次；每轮校验最多翻看三十二条属性索引条目，记录再多也不得抬高单轮开销。两个目标互相制约，不得为达成一个牺牲另一个。

## 对外方法

构造函数返回可用对象。`Config`、`Generation`、`Rule`、`Rules`、`RuleCount`、`RulesFor`、`AttributeSummary`、`Decision`、`Decisions`、`DecisionCount`、`SubjectDecisions`、`SubjectDecisionCount`、`LastAudit`、`Stats` 只读当前状态；`Configure`、`RotateGeneration`、`RegisterRule`、`ReviseRule`、`Filter`、`Audit`、`Snapshot`、`Restore` 在桩状态下返回未实现错误或零值。

## 运行方式

```bash
cd "/mnt/d/CC-领域专项/工作区/batch67-go-3p/batch67-go-security-saml-attribute-filter"
export GOCACHE=/home/admin/.cache/go-build-2p
gofmt -w .
go build ./...
go vet ./...
go test ./... -count=1 -v
```

桩状态下 15 条用例全部失败（15 FAIL / 0 PASS / 0 SKIP），实现完成后应全部通过。
