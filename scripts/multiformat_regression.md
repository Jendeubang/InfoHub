# 多格式导入自动回归

脚本：

```text
scripts/multiformat_regression.py
```

用途：自动验证知识库能否正确处理多种文件格式。

## 覆盖范围

```text
txt / md / docx / pdf / png / xlsx
```

每种格式自动检查：

```text
生成虚构测试文件
→ 上传知识库
→ 等待解析完成
→ 审核发布
→ 限定当前文档问答
→ 验证唯一编号被召回
→ 输出 Markdown 报告
```

图片格式额外验证：

```text
图片中的文字能否被 OCR 并进入问答召回
```

## 运行方式

先获取管理员 access token，然后执行：

```bash
WEKNORA_TOKEN=<token> python scripts/multiformat_regression.py \
  --kb-id <知识库ID> \
  --output .workbuddy/testdata/multiformat-regression-latest.md
```

常用参数：

```text
--base-url           默认 http://localhost:8080/api/v1
--token              也可通过 WEKNORA_TOKEN 提供
--kb-id              目标知识库 ID
--formats            默认 txt,md,docx,pdf,png,xlsx
--parse-timeout      解析等待秒数，默认 300
--qa-attempts        问答重试次数，默认 2
--workers            并行格式数，默认 3
--actor-dept-id      审批人部门 ID，默认 2
--work-dir           测试文件生成目录
--output             Markdown 报告路径
```

## 退出码

```text
0 = 全部格式通过
1 = 至少一个格式失败
```

## 注意事项

- 测试文件使用虚构编号，不含真实业务数据；
- 问答会把 `knowledge_ids` 限定到当前文档，避免同批文件互相干扰；
- PNG 生成依赖 Pillow；
- DOCX / XLSX / PDF 使用标准库构造，不依赖 Office；
- 报告包含每种格式的上传、解析、发布、问答和引用数量。
