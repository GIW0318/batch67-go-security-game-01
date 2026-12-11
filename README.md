# batch69-go-infra-ip-fragment-reassembly

分片重组集合按标识、协议与地址对归并乱序到达的分片。每个分片记录偏移与长度，重复分片视为同一区间，重叠但不同的分片必须拒绝。当分片覆盖从零开始的连续区间且末片标记为结束后，数据报转入完成状态。集合数量、单组片数与数据报总长共同约束内存。

模块路径：`gsb/batch69-go-infra-ip-fragment-reassembly`
包名：`task`
实现文件：`ip_fragment_reassembly.go`
核心类型：`FragmentSet`
用例目录：`tests/`

## 可观测行为

- 同一分片重复到达只保留一份，分片数与总长度不变。
- 与已有区间重叠但边界不同的分片必须被拒绝，已有分片保持不变。
- 偏移的连续覆盖与末片标记共同决定完成，乱序到达不得提前完成。
- 集合数、单组分片数与数据报总长分别受限，超限请求必须被拒绝且状态不变。
- 导出的状态重新载入后，分片区间、覆盖长度与状态必须延续。

## 运行方式

```bash
go test ./...
```

测试从模块外部导入实现包：`import impl "gsb/batch69-go-infra-ip-fragment-reassembly"`。
