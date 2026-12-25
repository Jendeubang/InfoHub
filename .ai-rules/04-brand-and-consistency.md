# 04. 品牌一致性与代码质量规范

对应评审 Agent：`QualityBrandAgent`（权重 **15%**）

## 品牌统一
1. 新代码一律使用 `infohub_*` 命名空间、`[InfoHub]` 日志前缀与 `data-infohub-*` DOM 属性。
2. 禁止在业务组件中继续写入 `WeKnora_settings`、`WeKnora_theme`、`weknora_token`、`[WeKnora]` 或 `data-weknora-*`。
3. 历史键兼容迁移逻辑必须集中收敛在 `frontend/src/utils/storageKeys.ts`、`settingsStorage.ts`、`preferenceStorage.ts`、`useResourcePins.ts` 内。
4. `/api/v1/system/branding` 与 `/api/v1/system/capabilities` 的 `edition` 保持统一口径（`enterprise`）。

## 代码卫生与提交约束
5. 遗留 `TODO` / `FIXME` / `HACK` 建议关联 Issue 编号（例如 `TODO(#123): ...`）。
6. 禁止提交个人文档、调试截图、临时 `.tar.gz` 或构建产物。
