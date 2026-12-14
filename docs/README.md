# InfoHub 工程资源说明

本目录保留参与后端编译与契约测试的工程资源：

- `docs.go`、`swagger.json`、`swagger.yaml` 与契约/同步测试：参与后端编译和测试，`swagger.json` 与 `swagger.yaml` 由 `make docs` 生成，`docs.go` 通过 `//go:embed swagger.json` 加载。
- `images/`、`assets/`：工程静态资源目录。

产品简介、架构说明与快速部署指南请直接阅读仓库根目录的 [README.md](../README.md)。
