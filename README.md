# batch69-go-infra-hpack-dynamic-table

动态头表按插入顺序保存请求头字段，最新的字段编号最小。表同时受字节预算与条目数约束：新字段放不下时从最旧字段开始驱逐，缩小预算也必须立即释放空间。字段查找按名字返回全部匹配，编号会随删除与驱逐重新排列。

模块路径：`gsb/batch69-go-infra-hpack-dynamic-table`
包名：`task`
实现文件：`hpack_dynamic_table.go`
核心类型：`HPACKTable`
用例目录：`tests/`

## 可观测行为

- 最新插入的字段编号为 1，其余字段依次后移。
- 字节预算与条目数同时生效，超出的最旧字段被驱逐，剩余字段编号连续。
- 单个字段大于当前预算时必须被拒绝，表保持不变。
- 删除字段后编号重新排列，条目名额可以继续使用。
- 导出的状态重新载入后，字段顺序、字节数、预算与计数必须延续。

## 运行方式

```bash
go test ./...
```

测试从模块外部导入实现包：`import impl "gsb/batch69-go-infra-hpack-dynamic-table"`。
