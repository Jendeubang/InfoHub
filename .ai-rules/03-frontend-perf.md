# 03. 前端性能与工程规范

对应评审 Agent：`PerformanceAgent`（权重 **25%**）

## 首屏与分包准则
1. **保护登录首屏体积（当前基线 `1.19 MiB`）**
   - `frontend/src/main.ts`、`App.vue` 严禁静态全量引入 `tdesign-vue-next` 或重型库（`mermaid`、`highlight.js`、`pdfjs-dist`、`xlsx`、`docx-preview`、`@vue-office/pptx`）。
   - TDesign 组件通过 `unplugin-vue-components` + `TDesignResolver` 自动按需引入，命令式插件单独注册。
   - 重型弹窗、编辑器、文档预览与子视图必须使用 `defineAsyncComponent` 懒加载。
2. **单中文与轻认证包策略**
   - 企业版统一仅保留简体中文：登录/注册页加载轻量 `zh-CN-auth.ts`，进入业务路由后按需合并完整 `zh-CN.ts`。
   - 严禁重新静态或动态引入 `en-US` / `ru-RU` / `ko-KR` / `ja-JP` / `zh-TW` 大语言包或对应 TDesign locale。
3. **构建期静态预压缩与跨平台命名**
   - 保持 `vite.config.ts` 中 `emitGzipAssets()` 生成 `.gz` 产物，配合 Nginx `gzip_static on`。
   - 禁止创建仅大小写不同的同名模块文件（如 `ArtifactFileIcon.vue` 与 `artifactFileIcon.ts`），避免 Linux/Windows 构建冲突。
