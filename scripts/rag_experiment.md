# RAG 参数实验框架使用说明

`scripts/rag_experiment.py` 用**同一份问题集**顺序跑多组参数变体，调用 WeKnora 的
`POST /api/v1/sessions` 与 `POST /api/v1/knowledge-chat/{session_id}`，统计关键词命中、
引用数量与耗时，输出 Markdown 报告。

仅依赖 Python 3.8+ 标准库（无需 requests，无需 `.workbuddy`，不改上游代码）。

## 快速开始

```bash
export WEKNORA_TOKEN="<Bearer token>"

python scripts/rag_experiment.py \
  --kb-id kb-xxxx \
  --questions-file scripts/rag_experiment_questions.example.json \
  --variants-file scripts/rag_experiment_variants.example.json \
  --output scripts/rag_experiment_report.md \
  --limit 5          # 先冒烟；去掉即跑全量
```

参数：

| 参数 | 说明 |
| --- | --- |
| `--base-url` | API 根地址，默认 `http://localhost:8080/api/v1` |
| `--token` | Bearer token；缺省从环境变量 `WEKNORA_TOKEN` 读取（必需） |
| `--kb-id` | 参与问答的知识库 ID |
| `--questions-file` | 问题集 JSON 数组：`[{id, question, keywords}, ...]` |
| `--variants-file` | 变体 JSON 数组：`[{name, 可选参数...}, ...]` |
| `--output` | Markdown 报告路径，默认 `rag_experiment_report.md` |
| `--limit` | 每个变体只跑前 N 题 |
| `--match-mode` | `any`（默认，任一关键词出现）或 `all`（全部关键词出现） |
| `--timeout` | 单次请求超时秒数，默认 120 |
| `--apply-config` | 应用服务端检索参数（详见下节）；默认不启用 |

## 输入格式

问题集（`scripts/rag_experiment_questions.example.json`）：

```json
[{"id": "q001", "question": "……", "keywords": ["关键词A", "关键词B"]}]
```

- `id` 可省略（自动编号）；`question` 必填；`keywords` 缺省为 `[]`（该题不会命中）。
- 关键词建议 2~5 个稳定出现的专有名词或数字。

变体集（`scripts/rag_experiment_variants.example.json`）：

```json
[
  {"name": "baseline"},
  {"name": "low_threshold", "vector_threshold": 0.2, "rerank_threshold": 0.1, "top_k": 10},
  {"name": "chunking_512", "chunking": {"chunk_size": 512, "chunk_overlap": 64}}
]
```

支持字段：`rerank_threshold`、`top_k`、`vector_threshold`、`keyword_threshold`、
`rerank_top_k`、`embedding_top_k`、`chunking`。未声明的字段一律沿用服务端配置。

## 参数如何生效（重要）

- `knowledge-chat` 的请求体**不支持逐请求覆盖检索参数**（见
  `internal/handler/session/types.go` 的 `CreateKnowledgeQARequest`）；逐请求覆盖只在
  `POST /api/v1/knowledge-search` 上存在。
- 因此**默认**：脚本只把变体参数记入报告，不调用任何配置修改接口。此时各变体跑的是
  同一份服务端配置，适合先验证流程与统计口径；若要看参数差异，必须使用 `--apply-config`。
- 加 `--apply-config` 后，脚本对每个变体执行
  `PUT /api/v1/tenants/kv/retrieval-config`（字段见 `frontend/src/api/retrieval.ts`），
  跑完尽力恢复原配置。这是**空间级全局变更**，需要 Admin 权限，会影响同一空间的其他
  用户/会话；请不要在生产空间并发运行。
- 字段映射：`top_k -> rerank_top_k`；若要精确控制，直接在变体里写 `rerank_top_k` 或
  `embedding_top_k`。
- `chunking` 属于知识库/智能体配置，不在 `retrieval-config` 中。代码中已留 TODO：
  当前只记录、不应用；要做分块实验需使用独立知识库并扩展该 TODO。

## 与现有 124 题评测集衔接

框架只认 JSON，因此把 124 题导出成同一份 questions JSON 即可，所有变体共用它：

1. 从表格/评测平台导出每题的题干与期望关键词，生成
   `{"id": "001", "question": "...", "keywords": [...]}` 并组成数组；
   `id` 建议保留原评测集编号，便于与历史结果对齐。
2. 若来源是仓库 `dataset/qa_dataset.py` 的 Parquet 文件：`queries.parquet` 的
   `(id, text)` 映射为 `(id, question)`，从参考答案/相关段落提取 keywords。
   注意该工具面向 MS MARCO 类采样数据集，与 124 题集不是同一份数据，不要混用。
3. 固定问题集与 `--kb-id`，只改 `--variants-file`，逐组对比报告中的命中数、
   平均引用数和失败清单；用 `--limit 5` 先做冒烟，避免消耗免费额度。
4. 仓库内置评估接口 `POST /api/v1/evaluation` 输出 Precision/Recall/NDCG/MRR 等
   （需 Admin + Parquet 数据集），与本框架的“答案关键词命中 + 引用数 + 耗时”
   是互补视角，可交叉验证；两者不要相互替代。

## 报告内容

- 汇总表：variant、问题数、命中数、命中率、平均耗时、平均引用数、失败数、参数状态。
- 明细表：逐题命中情况、命中关键词、耗时、引用数、错误。
- 失败清单：按 variant 汇总失败题与原因。

引用数按 `references` 事件的 `knowledge_references` 中 chunk `id` 去重统计；
每题新建独立会话，避免历史对话污染答案。

## 已知限制

- 关键词命中是启发式指标，不等价于语义正确性；建议人工抽检。
- `knowledge-chat` 无法逐请求改参数；`--apply-config` 是空间级变更且需 Admin。
- `chunking` 暂未接入自动应用。
- 单题失败不中断整轮；存在失败题时脚本退出码为 1，输入/接口错误退出码为 2。
