# 企业业务评测集与自动回归套件 (`scripts/eval`)

用于每次调整提示词、切分参数、Embedding / Rerank 模型或知识库权限策略后，一键跑通 20 道真实企业业务用例的回归验收（零第三方依赖，仅使用 Python 3 标准库）。

## 目录文件
- `dataset_enterprise.json`：20 道标准企业题库（覆盖生产工艺、质量规程、公司制度、群聊沉淀、企微会议与微盘、端到端问答、边界拒答、离职人员 403 拦截）
- `run_eval.py`：自动回归执行器，输出终端记分卡及 JSON / Markdown 评测报告
- `test_eval_runner.py`：评测脚本自身单元测试

## 快速使用
```bash
# 1. 运行评测器单元测试
python3 -m unittest discover -s scripts/eval -p "test_*.py" -v

# 2. 对线上/测试环境执行全量业务回归并导出 Markdown 报告
python3 scripts/eval/run_eval.py \
  --base-url http://127.0.0.1:8080 \
  --api-key "<租户 Open API Key>" \
  --acting-user "YeZhenBang" \
  --min-pass-rate 85 \
  --output-md eval_report.md
```
