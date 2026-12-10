# 企业知识中台文档索引

## 核心交付文档（与代码变更强制同步维护）

- [技术开发文档（产品设计与技术实现说明）](./技术开发文档.md)
- [用户操作手册（含实机界面配图）](./用户操作手册.md)
- [产品宣传材料（售前客户推介版）](./产品宣传材料.md)

---

## 上游文档与工程资源说明

上游基础框架文档统一维护在 [website-docs](../website-docs/README.md)：

- [常见问题与升级排障](../website-docs/01-getting-started/05-troubleshooting.md)
- [API 参考](../website-docs/04-api/01-api-overview.md)
- [开发指南](../website-docs/06-development/01-dev-guide.md)
- [迁移对应表与剩余依赖](../website-docs/MIGRATION.md)

本目录仅保留以下工程资源及本入口说明：

- `docs.go`、`swagger.json`、`swagger.yaml` 与契约/同步测试：参与后端编译和测试，`swagger.json` 与 `swagger.yaml` 由 `make docs` 生成，`docs.go` 通过 `//go:embed swagger.json` 加载。
- `LITE.md`：Lite 发布包复制为离线 README。
- `images/`、`assets/`：README、Helm 等仍使用的图片资源。
- `poc/docker-sandbox/`：独立 Go 实验模块，保留源码和运行说明，不作为当前产品指南。

这些资源尚有编译、发布或历史实验用途，不能直接整目录删除。新的产品说明不要再放入此处。
