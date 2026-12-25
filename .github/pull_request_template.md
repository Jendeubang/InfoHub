<!-- PR 标题请遵循 Conventional Commits，例如：`feat: ...`、`fix: ...`、`ci: ...` -->

## 变更说明
<!-- 简要描述本次 PR/MR 的背景、目标与改动内容 -->

## 变更类型
- [ ] 🐛 Bug 修复
- [ ] ✨ 新功能
- [ ] ⚡ 性能优化
- [ ] 🔒 安全加固
- [ ] 🎨 重构 / 清理
- [ ] 🧪 测试补充
- [ ] 🔧 CI/CD / 配置 / 文档

## 验收工作流自查（必过门禁）

### 1. 自进化规则目录（`.ai-rules/`）合规
- [ ] 已对照 [AGENTS.md](../AGENTS.md) 与 `.ai-rules/` 对应领域规范自查
- [ ] 未新增 `localStorage` 明文令牌、硬编码密钥、`WeKnora_` 历史键或内联 `<script>`
- [ ] 若改动 `frontend/package.json`，已同步提交 `frontend/package-lock.json`

### 2. 多 Agent AICR 预审与打分
- [ ] 已本机预审：`powershell -ExecutionPolicy Bypass -File scripts/aicr/run_local.ps1`（或 `python scripts/aicr/run_aicr.py --base origin/master`）
- [ ] PR 自动触发的 **Multi-Agent AICR Review** 无 **`P0` 阻断项**（评分 ≥ B 或已说明 `P1` 处理方式）

### 3. CI/CD 与测试验证
<!-- 填写执行的测试命令与结果 -->
- [ ] **InfoHub CI**（`Go & Python & Scripts Tests` + `Frontend Tests & Build`）已全部绿灯
- [ ] 已补充或更新受影响模块的单元测试

### 4. 模块负责人人工审批（`.github/CODEOWNERS`）
- [ ] 已由本次改动涉及的全部模块负责人人工 **Approve**

### 5. 规则自进化反馈（如适用）
- [ ] 本次 Review 发现的新风险模式，已通过 `scripts/aicr/evolve_rule.py` 沉淀至 `.ai-rules/rules.json` 与 `EVOLUTION_LOG.md`

## 截图 / 实测证据
<!-- UI 变更或公网安全/性能改动请附上前后对比 -->
