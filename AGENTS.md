# InfoHub 仓库 AI 辅助开发总规范（AGENTS.md）

任何 AI 编程助手（Antigravity、WorkBuddy、Cursor、Claude Code 等）或开发者在本仓库改动代码时，必须遵循以下闭环验收流程：

## 1. 编码前必读：自进化规则目录 `.ai-rules/`

| 领域 | 规范文件 | 核心门禁 |
| :--- | :--- | :--- |
| 规则总览与进化机制 | [.ai-rules/README.md](.ai-rules/README.md) | `P0` 阻断 / `P1` 高危 / `P2` 建议 |
| 安全与合规 | [.ai-rules/01-security.md](.ai-rules/01-security.md) | 令牌纯内存化、HttpOnly+Secure Cookie、真鉴权、无沙箱熔断 |
| Go 后端架构与隔离 | [.ai-rules/02-architecture-go.md](.ai-rules/02-architecture-go.md) | 租户/`chat_id` 隔离、扩展注册表、错误上下文 |
| 前端性能与工程 | [.ai-rules/03-frontend-perf.md](.ai-rules/03-frontend-perf.md) | 首屏禁引重型依赖、TDesign 按需加载、单中文、预压缩 |
| 品牌与一致性 | [.ai-rules/04-brand-and-consistency.md](.ai-rules/04-brand-and-consistency.md) | 禁新增 `WeKnora_` / `weknora_` 键与日志、口径统一 |
| 测试与发布卫生 | [.ai-rules/05-testing-and-release.md](.ai-rules/05-testing-and-release.md) | 必配单测、锁文件同步、40 GB 零膨胀部署 |
| 演进日志 | [.ai-rules/EVOLUTION_LOG.md](.ai-rules/EVOLUTION_LOG.md) | 记录每次从 Review / 事故沉淀的新规则 |

机器可读规则库位于 `.ai-rules/rules.json`，直接驱动多 Agent AICR 自动扫描与打分。

## 2. 提交前必做：本机多 Agent AICR 预审

```powershell
# Windows 一键预审（对比 origin/master...HEAD 或暂存区）
powershell -ExecutionPolicy Bypass -File scripts/aicr/run_local.ps1
powershell -ExecutionPolicy Bypass -File scripts/aicr/run_local.ps1 -Staged

# 跨平台直接调用
python scripts/aicr/run_aicr.py --base origin/master --no-llm
```

- 出现任何 **`P0` 阻断项** 必须修复后才能提交 PR/MR。
- 若存在 `AICR_API_KEY`（OpenAI 兼容接口），AICR 会并发调用 4 个专业 Agent 进行语义级深度评审；未配置时自动降级为确定性静态规则扫描。

## 3. 人工评审与合并门禁

1. 所有变更必须通过 **CI/CD 流水线自动校验**（`InfoHub CI` + `Multi-Agent AICR Review`）。
2. 所有变更必须由 `.github/CODEOWNERS` 指定的**各受影响模块负责人人工 Approve** 后才能合并。

## 4. 规则自进化（沉淀经验）

每次在 PR Review、线上故障或安全审计中发现新模式时，使用以下命令一键沉淀进规则库并提交 PR：

```bash
python scripts/aicr/evolve_rule.py \
  --id SEC-NEW-01 \
  --agent security \
  --severity P0 \
  --title "禁止直接写入明文密钥" \
  --pattern "api_secret\s*=\s*['\"][^'\"]+['\"]" \
  --paths "*.go,*.ts" \
  --suggestion "改用环境变量或 KMS/Secret 注入" \
  --source "PR#123"
```
