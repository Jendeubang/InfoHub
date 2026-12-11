#!/usr/bin/env bash
# 企业知识中台 —— 交付上线前全量体检脚本 (Linux / macOS)
set -u

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"
ENV_FILE="${1:-${REPO_ROOT}/.env}"
OLLAMA_URL="${OLLAMA_URL:-http://127.0.0.1:11434}"

PASS=0; WARN=0; FAIL=0
report() {
  local st="$1" item="$2" detail="$3"
  case "$st" in
    PASS) PASS=$((PASS+1)); printf '\033[32m[PASS]\033[0m %-24s %s\n' "$item" "$detail" ;;
    WARN) WARN=$((WARN+1)); printf '\033[33m[WARN]\033[0m %-24s %s\n' "$item" "$detail" ;;
    FAIL) FAIL=$((FAIL+1)); printf '\033[31m[FAIL]\033[0m %-24s %s\n' "$item" "$detail" ;;
  esac
}

get_env() {
  local key="$1"
  [[ -f "${ENV_FILE}" ]] || return 0
  grep -E "^[[:space:]]*${key}=" "${ENV_FILE}" | tail -n 1 | cut -d'=' -f2- | tr -d '\r'
}

echo "======================================================================"
echo "  企业知识中台 —— 上线前全量交付体检 (Preflight Check)"
echo "======================================================================"

if [[ -f "${ENV_FILE}" ]]; then
  VER="$(get_env WEKNORA_VERSION)"
  ED="$(get_env WEKNORA_EDITION)"
  if [[ -z "${VER}" || "${VER}" == "latest" ]]; then
    report FAIL "1.镜像版本锁定" "WEKNORA_VERSION='${VER}'，生产交付禁止使用 latest"
  else
    report PASS "1.镜像版本锁定" "WEKNORA_VERSION=${VER}, Edition=${ED:-enterprise}"
  fi
  WEAK=""
  for k in JWT_SECRET ASR_AUTH_TOKEN WEKNORA_WECOM_SIDECAR_TOKEN; do
    v="$(get_env "$k")"
    if [[ ${#v} -lt 16 ]]; then WEAK="${WEAK} ${k}"; fi
  done
  if [[ -n "${WEAK}" ]]; then
    report WARN "1.核心密钥强度" "以下密钥为空或短于 16 位:${WEAK}"
  else
    report PASS "1.核心密钥强度" "JWT / ASR / Sidecar 均已配置高强度密钥"
  fi
else
  report FAIL "1.环境变量文件" "未找到 ${ENV_FILE}（可先运行 ./scripts/init_customer.sh 生成）"
fi

if docker ps >/dev/null 2>&1; then
  MISSING_REQ=""
  for c in WeKnora-app WeKnora-frontend WeKnora-postgres WeKnora-redis WeKnora-docreader; do
    docker ps --format '{{.Names}}' | grep -qx "$c" || MISSING_REQ="${MISSING_REQ} ${c}"
  done
  MISSING_OPT=""
  for c in WeKnora-asr WeKnora-wecom-cli; do
    docker ps --format '{{.Names}}' | grep -qx "$c" || MISSING_OPT="${MISSING_OPT} ${c}"
  done
  if [[ -n "${MISSING_REQ}" ]]; then
    report FAIL "2.核心容器状态" "未运行:${MISSING_REQ}"
  elif [[ -n "${MISSING_OPT}" ]]; then
    report WARN "2.容器运行状态" "核心容器正常；可选扩展容器未运行:${MISSING_OPT}"
  else
    report PASS "2.容器运行状态" "全部 7 个核心与扩展容器均运行正常"
  fi
else
  report FAIL "2.Docker 引擎" "无法连接 Docker 引擎"
fi

DB_USER="$(get_env DB_USER)"; DB_USER="${DB_USER:-postgres}"
DB_NAME="$(get_env DB_NAME)"; DB_NAME="${DB_NAME:-WeKnora}"
PG_VER="$(docker exec WeKnora-postgres psql -U "${DB_USER}" -d "${DB_NAME}" -t -A -c "SELECT extversion FROM pg_extension WHERE extname='vector';" 2>/dev/null | tr -d '\r\n')"
if [[ -n "${PG_VER}" ]]; then
  report PASS "3.PostgreSQL/pgvector" "连通正常，pgvector=${PG_VER}"
  FAIL_DOCS="$(docker exec WeKnora-postgres psql -U "${DB_USER}" -d "${DB_NAME}" -t -A -c "SELECT count(*) FROM knowledges WHERE parse_status='failed' AND deleted_at IS NULL;" 2>/dev/null | tr -d '\r\n')"
  if [[ "${FAIL_DOCS:-0}" -gt 0 ]]; then
    report WARN "3.知识库文档解析" "存在 ${FAIL_DOCS} 篇解析失败(failed)文档"
  else
    report PASS "3.知识库文档解析" "无解析失败文档"
  fi
else
  report FAIL "3.PostgreSQL/pgvector" "无法连接数据库或未安装 pgvector"
fi

REDIS_PASS="$(get_env REDIS_PASSWORD)"
if [[ -n "${REDIS_PASS}" ]]; then
  RPING="$(docker exec WeKnora-redis redis-cli -a "${REDIS_PASS}" --no-auth-warning PING 2>/dev/null | tr -d '\r\n')"
else
  RPING="$(docker exec WeKnora-redis redis-cli PING 2>/dev/null | tr -d '\r\n')"
fi
if [[ "${RPING}" == "PONG" ]]; then
  report PASS "4.Redis 队列与持久化" "PING=PONG"
else
  report FAIL "4.Redis 队列与持久化" "Redis 不可达或密码不匹配"
fi

if curl -fsS --max-time 5 "${OLLAMA_URL}/api/tags" >/dev/null 2>&1; then
  report PASS "5.本地 Ollama 服务" "在线 (${OLLAMA_URL})"
else
  report WARN "5.本地 Ollama 服务" "未检测到本机 Ollama (${OLLAMA_URL})"
fi

if docker exec WeKnora-app python3 -c "import urllib.request,json; d=json.loads(urllib.request.urlopen('http://asr:9000/health',timeout=5).read().decode()); assert d.get('status')=='ok'" >/dev/null 2>&1; then
  report PASS "6.容器化本地 ASR" "内网 http://asr:9000 正常"
else
  report WARN "6.容器化本地 ASR" "WeKnora-asr 不可达"
fi

if docker exec WeKnora-app python3 -c "import urllib.request; assert '\"ok\"' in urllib.request.urlopen('http://wecom-cli:8766/health',timeout=5).read().decode()" >/dev/null 2>&1; then
  report PASS "7.企微 Sidecar" "内网 http://wecom-cli:8766 正常"
else
  report WARN "7.企微 Sidecar" "WeKnora-wecom-cli 不可达"
fi

BAD_EMB="$(docker exec WeKnora-postgres psql -U "${DB_USER}" -d "${DB_NAME}" -t -A -c "SELECT kb.name FROM knowledge_bases kb JOIN kb_sensitivity ks ON ks.kb_id=kb.id JOIN models m ON m.id=kb.embedding_model_id WHERE kb.deleted_at IS NULL AND ks.level IN ('SENSITIVE','RESTRICTED') AND m.source <> 'local';" 2>/dev/null | tr -d '\r')"
if [[ -n "${BAD_EMB}" ]]; then
  report FAIL "8.涉密向量合规检查" "存在涉密/机密知识库绑定云端向量模型: ${BAD_EMB}"
else
  report PASS "8.涉密向量合规检查" "全部涉密/机密知识库符合本地向量隔离要求"
fi

CLOUD_FLAG="$(get_env HYBRID_CLOUD_EGRESS_ENABLED | tr '[:upper:]' '[:lower:]')"
if [[ "${CLOUD_FLAG}" == "true" || "${CLOUD_FLAG}" == "1" ]]; then
  if docker exec WeKnora-app python3 -c "import socket,ssl; ip=socket.gethostbyname('dashscope.aliyuncs.com'); s=ssl.create_default_context().wrap_socket(socket.create_connection(('dashscope.aliyuncs.com',443),timeout=8),server_hostname='dashscope.aliyuncs.com'); s.close()" >/dev/null 2>&1; then
    report PASS "8.云端模型网络直连" "容器直连 dashscope.aliyuncs.com:443 正常"
  else
    report FAIL "8.云端模型网络直连" "容器连接 dashscope.aliyuncs.com:443 失败"
  fi
else
  report PASS "8.混合部署出域模式" "纯私有本地模式（跳过云端域名检测）"
fi

echo "======================================================================"
echo "  体检汇总: PASS=${PASS}  WARN=${WARN}  FAIL=${FAIL}"
echo "======================================================================"
[[ "${FAIL}" -eq 0 ]]
