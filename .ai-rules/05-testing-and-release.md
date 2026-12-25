# 05. 测试、CI/CD 与发布卫生规范

1. **变更必配测试**
   - 新增/修改后端安全中间件、权限策略或核心工具时，必须同步编写 `*_test.go`。
   - 新增/修改前端认证、存储键、i18n 或分包逻辑时，必须同步补充 `*.test.ts` 并通过 `npx tsx --test --test-concurrency=1`。
   - 禁止无理由使用 `t.Skip` 掩盖失败测试。
2. **依赖锁文件同步**
   - 修改 `frontend/package.json` 必须同步提交 `frontend/package-lock.json`，确保 CI 中 `npm ci` 可复现通过。
3. **40 GB 小盘零膨胀部署约束**
   - 线上腾讯云服务器磁盘余量有限，禁止在云端执行 `docker build` 或随意叠加新镜像层。
   - 默认通过 GitHub Actions `InfoHub CI` 免 TCR 热更新 CD（或本机 `scripts/deploy-cloud.ps1`）同步二进制与静态包。
4. **验收闭环顺序**
   - AI 预审（`scripts/aicr/run_local.ps1`） → 推送 PR 触发 `InfoHub CI` + `Multi-Agent AICR Review` → 各受影响模块 `CODEOWNERS` 负责人人工 Approve → 合并上线。
