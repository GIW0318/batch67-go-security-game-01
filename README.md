# batch67-go-secret-rotation-ring-01

- 模块路径：`gsb/batch67-go-secret-rotation-ring-01`
- 包名：`task`
- 实现文件：`secret_rotation_ring.go`
- 主类型：`SecretRotationRing`
- 用例目录：`tests/`

## 机制

密钥环以一张共享表为核心：每把密钥记录标识、状态、代际、生效时刻、退休时刻与字节数；整环任意时刻只允许一把活动密钥，只有活动密钥可以加密新密文，重叠态密钥只能在窗口内解密旧密文，退休态密钥一律不得解密。

轮换时，原活动密钥被降为重叠态，退休时刻取当前时刻加重叠窗口，生效时刻保持不变；新密钥成为唯一活动密钥，代际自增。重叠窗口到期后，密钥在下一次访问时惰性转为退休态；显式退休可立即把重叠密钥置为退休态。恢复必须全量校验快照：重复标识、两个活动密钥、重叠密钥的退休时刻早于生效时刻、重叠窗口已经过去、代际矛盾，任一出现都整环拒绝且原状态不变。

## 两个目标

- 目标一（正确性）：同一密钥标识重复登记被拒绝；任意时刻活动密钥数为 1；重叠窗口内旧密文可解，窗口结束或显式退休后解密成功数为 0；非法快照整环拒绝并保持原状态。
- 目标二（硬指标）：解密处理能力不低于每秒五十万次；密钥环常驻内存不超过八兆字节；并发轮换时代际单调递增、加解密计数无漂移。两个目标互相制约，不得为达成一个牺牲另一个。

## 六样落地

1. 共享状态：`Rotate`、`Encrypt`、`Decrypt`、`Retire`、`Verify`、`Reencrypt`、`Lookup`、`Snapshot`、`Restore` 读写同一张密钥环与同一份计数。
2. 目标二硬指标：密钥数量与字节上限在轮换与恢复处强制，退休密钥解密成功计数恒为 0。
3. 生命周期闭环：活动 -> 重叠 -> 退休，窗口内可解、窗口结束与显式退休后严格拒绝。
4. 快照自洽：重复标识、两个活动密钥、退休早于生效、窗口已过、代际矛盾均判非法。
5. 并发写者：32 路并发轮换只验证全部成功返回且不 panic，唯一活动密钥与代际单调留在机制要求中。
6. 擦边输入：单线程连续轮换、活动密钥密文、合法快照恢复。

## 用例清单（15）

1. `TestConfigureRejectsInvalidBounds` — 非正的密钥数、字节数、重叠窗口一律拒绝，计数不变。
2. `TestNewRingStartsWithEmptyRingAndConfig` — 构造函数可用、初始环为空、合法配置改写生效。
3. `TestRotateSingleKeyBecomesActive` — 单线程首次轮换得到活动密钥、代际 1、生效时刻与字节数。
4. `TestRotateAdvancesGeneration` — 连续轮换时代际自增到 2，新密钥成为活动密钥。
5. `TestRotateRejectsDuplicateKeyID` — 重复标识拒绝且原密钥逐项不变。
6. `TestRotateEnforcesKeyRingCapacityAndBytes` — 密钥数量上限与字节上限均以预算错误拒绝。
7. `TestEncryptUsesOnlyActiveKey` — 加密只接受活动密钥，降级后的旧密钥拒绝加密。
8. `TestDecryptAcceptsActiveCipher` — 活动密钥产生的密文可解且解密计数加一。
9. `TestDecryptRejectsUnknownKey` — 未知密钥拒绝且解密成功计数不增加。
10. `TestRetireMarksKey` — 显式退休只标记状态，重复退休幂等，活动密钥拒绝退休。
11. `TestVerifyReportsKeyState` — 活动、重叠、未知、退休四种状态的校验结论。
12. `TestClockAdvance` — 时钟推进跨过重叠窗口后，查询到的密钥状态为退休。
13. `TestReencryptMovesCiphertextToActiveKey` — 旧密文重封到活动代际，退休后重封拒绝。
14. `TestRestoreAcceptsValidSnapshotAndRejectsMalformed` — 快照分离、合法恢复成功、非法快照整环回滚。
15. `TestConcurrentRotateDoesNotPanic` — 32 路并发轮换全部成功返回且不 panic。

其中第 4、14 条是擦边用例：单线程连续轮换与合法快照恢复都停在安全侧；第 8、9、10、12、15 条同样只覆盖安全侧路径，不触碰退休密钥与并发代际的缺陷交互。

## 运行方式

```bash
go test ./... -count=1 -v
```
