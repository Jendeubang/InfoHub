#!/usr/bin/env bash
# InfoHub 企业知识中台 —— 客户/生产环境一键交付初始化脚本 (Linux / macOS)
# 用法示例：
#   ./scripts/init_customer.sh --production --domain kb.xiaozhifeng.com --acme-email admin@xiaozhifeng.com --output .env.production
#   ./scripts/init_customer.sh --non-interactive --production --brand-name "小智蜂知识中台" --kb-name "小智蜂知识库" --registry ccr.ccs.tencentyun.com/xiaozhifeng --domain kb.xiaozhifeng.com --output .env.production --force
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"
DEFAULT_VERSION="$(tr -d '\r\n ' < "${REPO_ROOT}/VERSION" 2>/dev/null || echo "0.1.4")"

EDITION=""
BRAND_NAME=""
KB_NAME=""
DESCRIPTION=""
COPYRIGHT=""
SUPPORT_CONTACT=""
REGISTRY_PREFIX="infohub"
DOMAIN=""
ACME_EMAIL=""
ENABLE_HYBRID_CLOUD="true"
ENABLE_WECOM_WORKSPACE="true"
ENABLE_APPROVAL_NOTIFY="true"
CLOUD_WHITELIST="dashscope.aliyuncs.com"
PRODUCTION="false"
OUTPUT=""
FORCE="false"
NON_INTERACTIVE="false"

while [[ $# -gt 0 ]]; do
  case "$1" in
    --production) PRODUCTION="true"; shift ;;
    --edition) EDITION="${2:-}"; shift 2 ;;
    --brand-name) BRAND_NAME="${2:-}"; shift 2 ;;
    --kb-name) KB_NAME="${2:-}"; shift 2 ;;
    --description) DESCRIPTION="${2:-}"; shift 2 ;;
    --copyright) COPYRIGHT="${2:-}"; shift 2 ;;
    --support-contact) SUPPORT_CONTACT="${2:-}"; shift 2 ;;
    --registry|--image-prefix) REGISTRY_PREFIX="${2:-infohub}"; shift 2 ;;
    --domain) DOMAIN="${2:-}"; shift 2 ;;
    --acme-email) ACME_EMAIL="${2:-}"; shift 2 ;;
    --enable-hybrid-cloud) ENABLE_HYBRID_CLOUD="true"; shift ;;
    --disable-hybrid-cloud) ENABLE_HYBRID_CLOUD="false"; shift ;;
    --enable-wecom-workspace) ENABLE_WECOM_WORKSPACE="true"; shift ;;
    --disable-wecom-workspace) ENABLE_WECOM_WORKSPACE="false"; shift ;;
    --enable-approval-notify) ENABLE_APPROVAL_NOTIFY="true"; shift ;;
    --cloud-whitelist) CLOUD_WHITELIST="${2:-}"; shift 2 ;;
    --output) OUTPUT="${2:-}"; shift 2 ;;
    --force) FORCE="true"; shift ;;
    --non-interactive) NON_INTERACTIVE="true"; shift ;;
    -h|--help)
      sed -n '2,6p' "$0"
      exit 0
      ;;
    *) echo "[ERR] 未知参数: $1" >&2; exit 1 ;;
  esac
done

if [[ "${PRODUCTION}" == "true" && -f "${REPO_ROOT}/.env.production.example" ]]; then
  TEMPLATE_PATH="${REPO_ROOT}/.env.production.example"
  OUTPUT="${OUTPUT:-${REPO_ROOT}/.env.production}"
else
  TEMPLATE_PATH="${REPO_ROOT}/.env.example"
  OUTPUT="${OUTPUT:-${REPO_ROOT}/.env}"
fi

[[ -f "${TEMPLATE_PATH}" ]] || { echo "[ERR] 未找到模板文件: ${TEMPLATE_PATH}" >&2; exit 1; }
if [[ -f "${OUTPUT}" && "${FORCE}" != "true" ]]; then
  echo "[ERR] 目标文件已存在: ${OUTPUT}（如需覆盖请传 --force，或通过 --output 指定新文件）" >&2
  exit 1
fi

gen_hex() {
  local bytes="${1:-24}"
  if command -v openssl >/dev/null 2>&1; then
    openssl rand -hex "${bytes}"
  else
    python3 -c "import secrets; print(secrets.token_hex(${bytes}))"
  fi
}

if [[ "${NON_INTERACTIVE}" != "true" ]]; then
  echo "============================================================"
  echo "  InfoHub 企业知识中台 —— 生产/客户交付初始化向导 (v${DEFAULT_VERSION})"
  echo "============================================================"
  if [[ -z "${EDITION}" ]]; then
    read -r -p "1. 选择发行档位 [standard / enterprise / regulated] (默认: enterprise): " EDITION
    EDITION="${EDITION:-enterprise}"
  fi
  if [[ -z "${BRAND_NAME}" ]]; then
    read -r -p "2. 产品品牌名称 (默认: InfoHub): " BRAND_NAME
    BRAND_NAME="${BRAND_NAME:-InfoHub}"
  fi
  if [[ -z "${KB_NAME}" ]]; then
    read -r -p "3. 知识库品牌名称 (默认: InfoHub 知识库): " KB_NAME
    KB_NAME="${KB_NAME:-InfoHub 知识库}"
  fi
  if [[ -z "${DESCRIPTION}" ]]; then
    read -r -p "4. 站点描述 (默认: InfoHub 企业知识中台与智能问答助手): " DESCRIPTION
    DESCRIPTION="${DESCRIPTION:-InfoHub 企业知识中台与智能问答助手}"
  fi
  if [[ -z "${DOMAIN}" ]]; then
    read -r -p "5. 公网 HTTPS 域名 (如 kb.xiaozhifeng.com，暂不配直接回车): " DOMAIN || true
  fi
  if [[ -n "${DOMAIN}" && -z "${ACME_EMAIL}" ]]; then
    read -r -p "6. HTTPS 证书通知邮箱 (如 admin@${DOMAIN}): " ACME_EMAIL || true
    ACME_EMAIL="${ACME_EMAIL:-admin@${DOMAIN}}"
  fi
  read -r -p "7. 版权声明 (可选，回车跳过): " COPYRIGHT_IN || true
  [[ -n "${COPYRIGHT_IN:-}" ]] && COPYRIGHT="${COPYRIGHT_IN}"
  read -r -p "8. 技术支持联系方式 (可选，回车跳过): " SUPPORT_IN || true
  [[ -n "${SUPPORT_IN:-}" ]] && SUPPORT_CONTACT="${SUPPORT_IN}"
  read -r -p "9. 是否解锁非敏感数据云端 API 通道? [Y/n]: " ANS || true
  [[ "${ANS:-}" =~ ^[nN] ]] && ENABLE_HYBRID_CLOUD="false"
  read -r -p "10. 是否启用企微会议纪要与微盘自动同步? [Y/n]: " ANS || true
  [[ "${ANS:-}" =~ ^[nN] ]] && ENABLE_WECOM_WORKSPACE="false"
  read -r -p "11. 是否启用审批与双人复核企微主动通知? [Y/n]: " ANS || true
  [[ "${ANS:-}" =~ ^[nN] ]] && ENABLE_APPROVAL_NOTIFY="false"
else
  EDITION="${EDITION:-enterprise}"
  BRAND_NAME="${BRAND_NAME:-InfoHub}"
  KB_NAME="${KB_NAME:-InfoHub 知识库}"
  DESCRIPTION="${DESCRIPTION:-InfoHub 企业知识中台与智能问答助手}"
fi

case "${EDITION}" in
  standard|enterprise|regulated) ;;
  *) echo "[ERR] 非法档位: ${EDITION}" >&2; exit 1 ;;
esac

# 生成全部高强度密钥（特别注意：SYSTEM_AES_KEY 必须严格 32 字节 = 16 bytes hex）
DB_PASSWORD="$(gen_hex 16)"
REDIS_PASSWORD="$(gen_hex 16)"
JWT_SECRET="$(gen_hex 32)"
SYSTEM_AES_KEY="$(gen_hex 16)"
SYSTEM_SIGNING_KEY="$(gen_hex 32)"
ASR_TOKEN="$(gen_hex 24)"
SIDECAR_TOKEN="$(gen_hex 24)"

SSRF_EXTRA="searxng,qdrant,milvus,weaviate,doris-fe,doris-be,minio,host.docker.internal,openws.work.weixin.qq.com,qyapi.weixin.qq.com,api.meeting.qq.com,asr,wecom-cli"
[[ -n "${CLOUD_WHITELIST}" ]] && SSRF_EXTRA="${SSRF_EXTRA},${CLOUD_WHITELIST}"

OAUTH_CALLBACK=""
[[ -n "${DOMAIN}" ]] && OAUTH_CALLBACK="https://${DOMAIN}/api/v1/ext/wecom/oauth/callback"

mkdir -p "$(dirname "${OUTPUT}")"

python3 - "${TEMPLATE_PATH}" "${OUTPUT}" <<PY
import re, sys
src, dst = sys.argv[1], sys.argv[2]
updates = {
    "INFOHUB_IMAGE_PREFIX": "${REGISTRY_PREFIX%/}",
    "INFOHUB_VERSION": "${DEFAULT_VERSION}",
    "WEKNORA_VERSION": "${DEFAULT_VERSION}",
    "INFOHUB_EDITION": "${EDITION}",
    "WEKNORA_EDITION": "${EDITION}",
    "TZ": "Asia/Shanghai",
    "GIN_MODE": "release",
    "DISABLE_REGISTRATION": "true",
    "DB_PASSWORD": "${DB_PASSWORD}",
    "REDIS_PASSWORD": "${REDIS_PASSWORD}",
    "JWT_SECRET": "${JWT_SECRET}",
    "SYSTEM_AES_KEY": "${SYSTEM_AES_KEY}",
    "SYSTEM_SIGNING_KEY": "${SYSTEM_SIGNING_KEY}",
    "FEATURE_OPEN_API_ENABLED": "true",
    "FEATURE_LEXIANG_SYNC_ENABLED": "false",
    "FEATURE_IMAGE_SEARCH_ENABLED": "false",
    "FEATURE_WECOM_WORKSPACE_ENABLED": "${ENABLE_WECOM_WORKSPACE}",
    "WEKNORA_APPROVAL_NOTIFY_ENABLED": "${ENABLE_APPROVAL_NOTIFY}",
    "HYBRID_CLOUD_EGRESS_ENABLED": "${ENABLE_HYBRID_CLOUD}",
    "INFOHUB_BRAND_NAME": "${BRAND_NAME}",
    "INFOHUB_BRAND_KB_NAME": "${KB_NAME}",
    "INFOHUB_BRAND_PAGE_TITLE": "${BRAND_NAME}",
    "INFOHUB_BRAND_DESCRIPTION": "${DESCRIPTION}",
    "INFOHUB_BRAND_COPYRIGHT": "${COPYRIGHT}",
    "INFOHUB_BRAND_SUPPORT_CONTACT": "${SUPPORT_CONTACT}",
    "ASR_AUTH_TOKEN": "${ASR_TOKEN}",
    "ASR_PRELOAD_MODEL": "true",
    "WEKNORA_WECOM_SIDECAR_URL": "http://wecom-cli:8766",
    "WEKNORA_WECOM_SIDECAR_TOKEN": "${SIDECAR_TOKEN}",
    "WECOM_SIDECAR_TOKEN": "${SIDECAR_TOKEN}",
    "WEKNORA_CHAT_CAPTURE_BRIDGE_URL": "http://wecom-cli:8766",
    "WEKNORA_CHAT_CAPTURE_BRIDGE_TOKEN": "${SIDECAR_TOKEN}",
    "SSRF_WHITELIST_EXTRA": "${SSRF_EXTRA}",
}
if "${DOMAIN}":
    updates["INFOHUB_DOMAIN"] = "${DOMAIN}"
    updates["ACME_EMAIL"] = "${ACME_EMAIL}" or "admin@${DOMAIN}"
    updates["WECOM_OAUTH_REDIRECT_URI"] = "${OAUTH_CALLBACK}"

with open(src, "r", encoding="utf-8") as f:
    lines = f.read().splitlines()
for k, v in updates.items():
    pat = re.compile(r"^\s*#?\s*" + re.escape(k) + r"\s*=")
    replaced = False
    for idx, line in enumerate(lines):
        if pat.match(line):
            lines[idx] = f"{k}={v}"
            replaced = True
            break
    if not replaced:
        lines.append(f"{k}={v}")
with open(dst, "w", encoding="utf-8", newline="\n") as f:
    f.write("\n".join(lines) + "\n")
PY

chmod 600 "${OUTPUT}" 2>/dev/null || true

echo ""
echo "[OK] 生产交付配置文件已生成: ${OUTPUT}"
echo "  - 镜像版本  : ${REGISTRY_PREFIX%/}/infohub-*:${DEFAULT_VERSION} (Edition=${EDITION})"
echo "  - 强密钥状态: DB(32) / Redis(32) / JWT(64) / SYSTEM_AES_KEY(32字节) / SIGNING_KEY(64) / ASR(48) / Sidecar(48)"
[[ -n "${DOMAIN}" ]] && echo "  - HTTPS域名 : https://${DOMAIN} (ACME_EMAIL=${ACME_EMAIL:-admin@${DOMAIN}})"
echo "  - 重要提醒  : 请立即妥善备份 SYSTEM_AES_KEY，切勿提交到 Git！"
echo "  - 启动命令  : cp ${OUTPUT} .env && docker compose -f docker-compose.yml -f docker-compose.https.yml --profile asr --profile wecom-cli up -d"
