# InfoHub 企业知识中台

> 面向企业级落地的混合部署知识库、智能问答、企微协作沉淀与数据中台开放平台。

[![Go](https://img.shields.io/badge/Go-1.26-00ADD8)](https://go.dev/)
[![Vue](https://img.shields.io/badge/Vue-3-brightgreen)](https://vuejs.org/)
[![PostgreSQL](https://img.shields.io/badge/PostgreSQL-17%20%2B%20pgvector-336791)](https://www.postgresql.org/)
[![Docker](https://img.shields.io/badge/Docker-Compose-blue)](https://www.docker.com/)
[![License](https://img.shields.io/badge/license-MIT-lightgrey)](LICENSE)

## 项目简介

InfoHub 是一个基于 Go、Vue 3 与 PostgreSQL（pgvector）构建的可落地企业知识中台，覆盖多格式企业文档解析与受控治理、敏感/非敏感混合模型路由、企业微信机器人问答、群聊日/周/月自动归档、企微会议纪要与微盘同步、问答点踩纠偏闭环以及标准化 Open API 数据中台开放网关。

系统支持单企业多部门权限隔离、运行时零代码白标贴牌、可插拔功能模块档位控制与一键私有化交付，既可直接作为企业内部知识中枢投入生产，也可面向外部业务系统（ERP / OA / CRM / MES / 自研 Agent）提供统一的知识检索与问答底座。

## 产品能力

### 知识库与文档全生命周期治理

- 支持 PDF、Word、Excel、PPT、Markdown、TXT、图片与音频（本地 Whisper ASR 转写）等多格式文档解析入库
- 受控文档台账与状态机治理（草稿 → 待审 → 已发布 → 过期/归档），支持点击文件编号直接预览原文档与解析分块
- 受控文档三级临期企微预警（已逾期 / ≤7 天紧急临期 / ≤30 天常规临期），自动过滤已删除文档并按日去重
- 部门级与个人白名单访问授权，跨部门无权知识库自动拦截

### 混合部署与涉密防泄密路由

- 四级密级体系：`PUBLIC`（公开）/ `INTERNAL`（内部）/ `SENSITIVE`（敏感）/ `RESTRICTED`（机密）
- 非敏感数据可按域名白名单走云端大模型 API（如阿里云百炼）获得 1~3 秒高速高质量回答；涉密/机密数据强制锁定宿主机本地 Ollama（对话、视觉与向量模型全链路不出内网）
- 三道涉密本地向量硬守卫：密级升级、切换知识库向量模型、文档上传入库三处强校验，杜绝涉密原文在向量化阶段出域

### 企业微信协同与知识自动沉淀

- **智能机器人问答**：支持私聊与群聊 `@机器人` 检索问答，内置意图识别（闲聊/通用计算不误走知识库检索，省时省 Token）与权限前置守卫，离职员工即时阻断
- **群聊免审核自动沉淀**：针对白名单群自动过滤水聊、转写语音，维护「日报 / 周报 / 月报」三级幂等归档文档（同周期自动增量替换、无碎片），可直接提问「近一周/近一月群里发生了什么」
- **企微会议纪要与微盘同步**：基于容器化 Sidecar 定时增量同步企业微信智能会议纪要与微盘文档，支持解析失败自动冷却重试与一键重跑
- **企微扫码免登与通讯录联动**：支持 PC 浏览器企业微信扫码登录（QR SSO）与企微工作台静默免登，首次扫码自动绑定活跃员工，通讯录同步检测到离职/停用后联动停用本地账号并吊销会话令牌

### 问答点踩闭环与知识盲区治理

- Web 端聊天工具栏支持一键点赞/点踩并填写问题分类与纠偏口径；企微端支持员工直接回复 `反馈：...`、`点踩：...` 或 `纠偏：...` 零 Token 登记
- 系统监控台提供「问答反馈与知识盲区」台账，实时统计满意度与待补齐盲区，支持管理员将核实后的坏例一键沉淀为标准 Markdown FAQ 写入目标知识库

### 数据中台开放网关（`/api/open/v1/*`）

- 面向 ERP / OA / CRM / BI / 自研 AI Agent 提供标准 REST + OpenAPI 3.0.3 规范接口（`GET /api/open/v1/spec`）
- 支持租户级 API Key 最小权限能力位隔离（`retrieve` / `chat` / `ingest` / `impersonate` / `full_access`）与知识库范围限制
- 支持 `X-Acting-User-ID` 员工身份透传（兼容企微 `userid`、本地用户 ID、邮箱），完整穿透部门授权与离职拦截
- 支持 `external_id` 幂等写入/更新与级联清理，附带零依赖接入范例见 [Open API 示例包](scripts/openapi_demo/README.md)

### 可观测性监控与运维主动告警

- 全链路问答 Trace 追踪、Token 消耗与估算成本统计，支持点击 Trace ID 直接查看真实用户提问与 AI 回复原文及中文名称反查
- 后台运维巡检自动检测文档解析失败与近 1 小时链路报错激增，对瞬态网络/ASR 失败文档自动执行安全自愈重跑，并通过企微向管理员推送告警卡片
- 双人复核高危审批工单与全链路审计日志，支持操作追溯与合规导出

## 系统架构

~~~mermaid
flowchart LR
    WEB[Vue 3 / TDesign Web] --> NGINX[Nginx :80 / :443]
    WECOM[企业微信客户端 / 群聊 / 扫码] --> APP[InfoHub App :8080]
    EXT[ERP / OA / CRM / Agent] -->|/api/open/v1/*| APP
    NGINX --> APP
    APP --> PG[(PostgreSQL + pgvector)]
    APP --> REDIS[(Redis AOF)]
    APP --> DOC[DocReader gRPC :50051]
    APP --> ASR[Whisper ASR :9000]
    APP --> SIDECAR[WeCom Sidecar :8766]
    APP -->|涉密本地路由| OLLAMA[Host Ollama :11434]
    APP -->|非敏感白名单| CLOUD[云端 LLM / Embedding API]
~~~

## 技术栈

| 模块 | 技术 |
| --- | --- |
| 前端 | Vue 3、TypeScript、Vite 7、TDesign Vue Next、Pinia、Vue Router、Nginx 1.30 |
| 后端 | Go 1.26、Gin、GORM、Uber Dig、Asynq、OpenTelemetry |
| 数据与向量检索 | PostgreSQL 17（ParadeDB + pgvector）、Redis 7（AOF 持久化） |
| 文档与语音解析 | DocReader（gRPC）、faster-whisper（容器化本地 ASR） |
| AI 与混合路由 | Ollama（本地对话 / 视觉 / BGE 向量与重排）、阿里云百炼等 OpenAI 兼容云端 API |
| 企微集成 | 企业微信智能机器人长连接、企微 OAuth / PC 扫码 SSO、容器化 Sidecar |
| 部署与运维 | Docker Compose、PowerShell / Bash 交付初始化、全量体检、定时备份与隔离演练脚本 |

## 快速开始

### 1. 环境准备

- Docker 24+ 与 Docker Compose v2+
- 推荐服务器规格：4 核 16 GB 或 8 核 16 GB 内存、100 GB+ 磁盘（8~50 人团队轻量试点最低 4 核 8 GB + 4 GB Swap）
- 如启用涉密本地模型推理，在宿主机安装 [Ollama](https://ollama.com/) 并拉取 `bge-m3:latest`、`qwen3:4b`、`qwen3-vl:2b`

### 2. 初始化配置与启动

~~~bash
# 1. 拉取稳定版本代码
git clone --branch v0.1.1 --depth 1 https://github.com/Jendeubang/InfoHub.git infohub
cd infohub

# 2. 运行一键交付向导（选择档位、设置品牌白标、自动生成强随机密钥）
bash scripts/init_customer.sh

# 3. （可选）配置宿主机 Ollama 开机自启
sudo bash scripts/setup_ollama_autostart.sh

# 4. 编译并启动全套服务（核心 + 本地 ASR + 企微 Sidecar）
WITH_ANYDOC=0 docker compose --profile asr --profile wecom-cli up -d --build

# 5. （可选）绑定企业微信机器人凭证（登录态持久化在独立卷中）
docker compose --profile wecom-cli exec wecom-cli wecom-cli auth init
~~~

Windows 环境可使用对应的 PowerShell 脚本：`.\scripts\init_customer.ps1` 与 `.\scripts\setup_ollama_autostart.ps1 -Install`。

### 3. 运行时白标与模块档位配置

无需修改源码即可通过 `.env` 完成多客户贴牌与模块开关：

| 环境变量 | 说明 | 示例值 |
| --- | --- | --- |
| `INFOHUB_BRAND_NAME` | 品牌名称（左上角与登录页） | `InfoHub 企业知识助手` |
| `INFOHUB_BRAND_KB_NAME` | 知识库显示名称 | `InfoHub 企业知识库` |
| `INFOHUB_BRAND_PAGE_TITLE` | 浏览器标签页标题 | `InfoHub 企业知识中台` |
| `INFOHUB_BRAND_LOGO_URL` | 自定义 Logo URL | `https://kb.example.com/logo.png` |
| `INFOHUB_EDITION` | 可插拔发行档位 | `standard` / `enterprise` / `regulated` |
| `FRONTEND_PORT` | 对外 Web 端口（防端口冲突） | `80`（或 `8088`） |

### 4. 访问地址

| 入口 | 默认地址 | 说明 |
| --- | --- | --- |
| Web 控制台与问答端 | `http://localhost` | 生产环境建议配 Nginx/Caddy 反代并启用 HTTPS |
| Open API 3.0.3 规范 | `http://localhost/api/open/v1/spec` | 公开只读接口规范，可直接导入 Postman / Swagger |
| 健康检查 | `http://127.0.0.1:8080/health` | 仅本机回环暴露，不直接对外网开放 |

生产环境防火墙仅需开放 `TCP 80`、`TCP 443`（以及运维 `TCP 22`），严禁将数据库、Redis、ASR、Sidecar 或 Ollama 端口直接暴露到公网。

## 项目结构

~~~text
InfoHub/
├─ cmd/                     后端服务与工具入口
├─ config/                  默认配置与模型参数覆写清单
├─ docker/                  App / ASR / Sidecar 容器构建文件
├─ frontend/                Vue 3 + TDesign 前端工程与 6 个企业扩展管理台
├─ internal/
│  ├─ application/          核心 RAG、知识库、会话、模型与访问控制服务
│  ├─ extension/            企业级可插拔扩展模块
│  │  ├─ auditguard/        双人复核高危审批与防绕过守卫
│  │  ├─ chatcapture/       企微群聊免审核日/周/月分层幂等归档
│  │  ├─ docreview/         受控文档生命周期状态机与台账
│  │  ├─ modelrouter/       四级密级混合部署路由与涉密本地向量三道守卫
│  │  ├─ observability/     全链路问答 Trace、Token 与成本监控
│  │  ├─ openapi/           /api/open/v1/* 数据中台开放网关
│  │  ├─ qafeedback/        Web + 企微问答点赞/点踩闭环与一键沉淀 FAQ
│  │  ├─ registry/          可插拔模块注册中心与版本档位控制
│  │  ├─ wecom/             企微通讯录同步、PC 扫码免登与离职联动停权
│  │  ├─ wecomnotify/       企微审批、分级临期与运维主动告警及瞬态自愈
│  │  └─ wecomsync/         企微会议纪要与微盘自动增量同步
│  ├─ handler/              HTTP 接口处理器与运行时白标下发
│  ├─ im/                   企业微信等 IM 渠道适配与意图分流
│  └─ router/               路由注册与 RBAC 鉴权守卫
├─ migrations/              PostgreSQL 与 SQLite 双引擎增量迁移脚本
├─ scripts/
│  ├─ init_customer.*       双平台客户交付初始化向导
│  ├─ preflight_check.*     双平台 10 秒上线前全量体检脚本
│  ├─ backup_all.*          双平台全量定时备份（DB + 文件卷 + 企微凭证卷）
│  ├─ restore_all.*         安全隔离恢复演练（--drill-only）与生产灾备恢复
│  ├─ setup_ollama_autostart.*  宿主机 Ollama 开机自启脚本
│  ├─ openapi_demo/         外部 ERP / OA 系统零依赖对接范例
│  └─ eval/                 20 题企业业务评测集与自动回归脚本
└─ docker-compose.yml       完整容器编排与资源限额配置
~~~

## 测试与评测

### 后端核心扩展单元测试

~~~bash
go test -count=1 -v \
  ./internal/extension/wecomnotify/... \
  ./internal/extension/qafeedback/... \
  ./internal/extension/wecom/... \
  ./internal/extension/openapi/... \
  ./internal/extension/modelrouter/...
~~~

### 业务评测集自动回归

评测套件位于 [scripts/eval/](scripts/eval/README.md)，零第三方依赖（仅 Python 3 标准库），覆盖工艺规范、质量规程、公司制度、群聊归档、会议纪要/微盘、边界拒答与离职员工 `403` 拦截：

~~~bash
# 运行评测器自身单元测试
python3 -m unittest discover -s scripts/eval -p "test_*.py" -v

# 对线上或测试环境执行全量业务回归并导出 Markdown 记分卡
python3 scripts/eval/run_eval.py \
  --base-url http://127.0.0.1:8080 \
  --api-key "<OpenAPI_Key>" \
  --min-pass-rate 85 \
  --output-md eval_report.md
~~~

## 运维与容灾

~~~bash
# 1. 上线前全量体检（镜像版本、密钥强度、容器健康、pgvector、Redis AOF、Ollama、ASR、涉密合规、网络直连）
bash scripts/preflight_check.sh

# 2. 注册每日凌晨 02:30 自动全量备份（保留 14 天，失败自动发企微告警）
bash scripts/backup_all.sh --install-cron --backup-root /var/backups/infohub --retention-days 14

# 3. 零影响隔离恢复演练（校验 SHA-256、临时隔离库 pg_restore 行数核对、双卷解压校验并自动销毁临时资源）
bash scripts/restore_all.sh --backup-dir /var/backups/infohub/backup-<时间戳> --drill-only
~~~

## 安全设计

- 默认关闭公开注册，强制复杂密码策略，JWT 密钥与内部服务令牌均采用高强度随机密钥
- 敏感/机密知识库三道硬守卫强制锁定本地向量与本地推理模型，防止企业核心数据出域
- 企微扫码回调采用一次性签名 `state` 防 CSRF 与重放，严格校验站内相对路径防开放重定向
- 通讯录同步检测到离职或停用成员后联动停用本地账号并吊销未过期会话令牌，Web、企微与 Open API 同步拦阻
- Open API 网关实行按租户、按知识库范围、按能力位最小权限控制，高危系统操作受双人复核审批约束
- 基础设施容器均配置独立内存与 CPU 限额，且仅暴露必要前端入口端口

## 相关文档

- [Open API 外部系统对接示例](scripts/openapi_demo/README.md)
- [企业业务评测集使用说明](scripts/eval/README.md)
- [安全漏洞反馈策略](SECURITY.md)

## 许可证

本项目采用 MIT License，详见 [LICENSE](LICENSE)。
