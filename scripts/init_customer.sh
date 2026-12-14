#!/usr/bin/env bash
# 企业知识中台 —— 客户一键交付初始化脚本 (Linux / macOS)
# 用法示例：
#   ./scripts/init_customer.sh
#   ./scripts/init_customer.sh --non-interactive --edition enterprise --brand-name "星辰知识助手" --kb-name "星辰知识库" --enable-wecom-workspace --output ./.env.customer
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"
TEMPLATE_PATH="${REPO_ROOT}/.env.example"

EDITION=""
BRAND_NAME=""
KB_NAME=""
DESCRIPTION=""
COPYRIGHT=""
SUPPORT_CONTACT=""
ENABLE_HYBRID_CLOUD="false"
ENABLE_WECOM_WORKSPACE="false"
ENABLE_APPROVAL_NOTIFY="false"
CLOUD_WHITELIST="dashscope.aliyuncs.com"
OUTPUT="${REPO_ROOT}/.env"
FORCE="false"
NON_INTERACTIVE="false"

while [[ $# -gt 0 ]]; do
  case "$1" in
    --edition) EDITION="${2:-}"; shift 2 ;;
    --brand-name) BRAND_NAME="${2:-}"; shift 2 ;;
    --kb-name) KB_NAME="${2:-}"; shift 2 ;;
    --description) DESCRIPTION="${2:-}"; shift 2 ;;
    --copyright) COPYRIGHT="${2:-}"; shift 2 ;;
    --support-contact) SUPPORT_CONTACT="${2:-}"; shift 2 ;;
    --enable-hybrid-cloud) ENABLE_HYBRID_CLOUD="true"; shift ;;
    --enable-wecom-workspace) ENABLE_WECOM_WORKSPACE="true"; shift ;;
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
  echo "  InfoHub 企业知识中台 —— 客户一键交付初始化向导 (v0.9.0)"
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
  read -r -p "5. 版权声明 (可选，回车跳过): " COPYRIGHT_IN || true
  [[ -n "${COPYRIGHT_IN:-}" ]] && COPYRIGHT="${COPYRIGHT_IN}"
  read -r -p "6. 技术支持联系方式 (可选，回车跳过): " SUPPORT_IN || true
  [[ -n "${SUPPORT_IN:-}" ]] && SUPPORT_CONTACT="${SUPPORT_IN}"
  read -r -p "7. 是否解锁非敏感数据云端 API 通道? [y/N]: " ANS || true
  [[ "${ANS:-}" =~ ^[yY] ]] && ENABLE_HYBRID_CLOUD="true"
  read -r -p "8. 是否启用企微会议纪要与微盘自动同步? [Y/n]: " ANS || true
  [[ -z "${ANS:-}" || "${ANS}" =~ ^[yY] ]] && ENABLE_WECOM_WORKSPACE="true"
  read -r -p "9. 是否启用审批与双人复核企微主动通知? [Y/n]: " ANS || true
  [[ -z "${ANS:-}" || "${ANS}" =~ ^[yY] ]] && ENABLE_APPROVAL_NOTIFY="true"
else
  EDITION="${EDITION:-enterprise}"
  BRAND_NAME="${BRAND_NAME:-企业知识助手}"
  KB_NAME="${KB_NAME:-企业知识库}"
  DESCRIPTION="${DESCRIPTION:-企业知识中台与智能问答助手}"
fi

case "${EDITION}" in
  standard|enterprise|regulated) ;;
  *) echo "[ERR] 非法档位: ${EDITION}" >&2; exit 1 ;;
esac

DB_PASSWORD="$(gen_hex 16)"
REDIS_PASSWORD="$(gen_hex 16)"
JWT_SECRET="$(gen_hex 32)"
ASR_TOKEN="$(gen_hex 24)"
SIDECAR_TOKEN="$(gen_hex 24)"
SSRF_EXTRA="searxng,qdrant,milvus,weaviate,doris-fe,doris-be,minio,host.docker.internal,openws.work.weixin.qq.com,qyapi.weixin.qq.com,asr,wecom-cli"
[[ -n "${CLOUD_WHITELIST}" ]] && SSRF_EXTRA="${SSRF_EXTRA},${CLOUD_WHITELIST}"

python3 - "${TEMPLATE_PATH}" "${OUTPUT}" <<PY
import re, sys
src, dst = sys.argv[1], sys.argv[2]
updates = {
    "WEKNORA_VERSION": "0.9.0",
    "TZ": "Asia/Shanghai",
    "DB_PASSWORD": "${DB_PASSWORD}",
    "REDIS_PASSWORD": "${REDIS_PASSWORD}",
    "JWT_SECRET": "${JWT_SECRET}",
    "INFOHUB_EDITION": "${EDITION}",
    "WEKNORA_EDITION": "${EDITION}",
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

echo ""
echo "[OK] 客户交付配置文件已生成: ${OUTPUT}"
echo "  - 发行档位 : ${EDITION} (版本锁定 0.9.0)"
echo "  - 运行时白标: ${BRAND_NAME} / ${KB_NAME}"
echo "  - 下一步    : docker compose --profile asr --profile wecom-cli up -d && ./scripts/preflight_check.sh"
