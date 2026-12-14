#!/usr/bin/env bash
# InfoHub 企业知识中台 —— Linux 交付上线前全量体检脚本
# 用法：
#   ./scripts/preflight_check.sh
#   ./scripts/preflight_check.sh --env .env --cloud-only
set -u

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"
ENV_FILE="${REPO_ROOT}/.env"
OLLAMA_URL="${OLLAMA_URL:-http://127.0.0.1:11434}"
CLOUD_ONLY="false"

while [[ $# -gt 0 ]]; do
  case "$1" in
    --env) ENV_FILE="${2:-}"; shift 2 ;;
    --ollama-url) OLLAMA_URL="${2:-}"; shift 2 ;;
    --cloud-only) CLOUD_ONLY="true"; shift ;;
    -h|--help) sed -n '2,5p' "$0"; exit 0 ;;
    *)
      if [[ -f "$1" ]]; then ENV_FILE="$1"; shift
      else echo "[ERR] 未知参数: $1" >&2; exit 1
      fi
      ;;
  esac
done

PASS=0; WARN=0; FAIL=0
report() {
  local st="$1" item="$2" detail="$3"
  case "$st" in
    PASS) PASS=$((PASS+1)); printf '\033[32m[PASS]\033[0m %-26s %s\n' "$item" "$detail" ;;
    WARN) WARN=$((WARN+1)); printf '\033[33m[WARN]\033[0m %-26s %s\n' "$item" "$detail" ;;
    FAIL) FAIL=$((FAIL+1)); printf '\033[31m[FAIL]\033[0m %-26s %s\n' "$item" "$detail" ;;
  esac
}

get_env() {
  local key="$1"
  [[ -f "${ENV_FILE}" ]] || return 0
  grep -E "^[[:space:]]*${key}=" "${ENV_FILE}" | tail -n 1 | cut -d'=' -f2- | tr -d '\r' | sed -E 's/^["'\'']|["'\'']$//g'
}

is_placeholder_or_weak() {
  local v="$1"
  [[ -z "$v" || ${#v} -lt 16 || "$v" == __REPLACE* || "$v" == *"123456"* || "$v" == "postgres" || "$v" == "postgres123" || "$v" == "redis123" ]]
}

echo "======================================================================"
echo "  InfoHub 企业知识中台 —— Linux 上线前全量交付体检 (Preflight Check)"
echo "======================================================================"

# 1. 环境变量、镜像命名与核心密钥强度
if [[ -f "${ENV_FILE}" ]]; then
  VER="$(get_env INFOHUB_VERSION)"
  [[ -z "${VER}" ]] && VER="$(get_env WEKNORA_VERSION)"
  PREFIX="$(get_env INFOHUB_IMAGE_PREFIX)"
  PREFIX="${PREFIX:-infohub}"
  ED="$(get_env INFOHUB_EDITION)"
  [[ -z "${ED}" ]] && ED="$(get_env WEKNORA_EDITION)"

  if [[ -z "${VER}" || "${VER}" == "latest" ]]; then
    report FAIL "1.镜像版本锁定" "INFOHUB_VERSION='${VER}'，生产交付禁止使用 latest 或留空"
  elif [[ "${PREFIX}" == *"wechatopenai"* ]]; then
    report FAIL "1.镜像命名隔离" "INFOHUB_IMAGE_PREFIX='${PREFIX}' 仍指向官方上游，可能覆盖定制代码"
  else
    report PASS "1.镜像版本与命名" "${PREFIX}/infohub-*:${VER}, Edition=${ED:-enterprise}"
  fi

  AES_KEY="$(get_env SYSTEM_AES_KEY)"
  if [[ -z "${AES_KEY}" || "${AES_KEY}" == __REPLACE* ]]; then
    report FAIL "1.AES落盘加密密钥" "SYSTEM_AES_KEY 未配置，数据库中的 API Key / 企微凭证将明文存储"
  elif [[ ${#AES_KEY} -ne 32 ]]; then
    report FAIL "1.AES落盘加密密钥" "SYSTEM_AES_KEY 长度为 ${#AES_KEY} 字节（必须严格等于 32 字节，否则加密被静默禁用）"
  else
    report PASS "1.AES落盘加密密钥" "SYSTEM_AES_KEY 已配置且长度合法 (32 bytes)"
  fi

  WEAK=""
  for k in DB_PASSWORD REDIS_PASSWORD JWT_SECRET ASR_AUTH_TOKEN WEKNORA_WECOM_SIDECAR_TOKEN; do
    v="$(get_env "$k")"
    if is_placeholder_or_weak "$v"; then WEAK="${WEAK} ${k}"; fi
  done
  if [[ -n "${WEAK}" ]]; then
    report FAIL "1.核心密钥强度" "以下密钥为空/占位符或属于弱密码:${WEAK}"
  else
    report PASS "1.核心密钥强度" "DB / Redis / JWT / ASR / Sidecar 均已配置高强度随机密钥"
  fi

  GIN_M="$(get_env GIN_MODE)"
  DIS_REG="$(get_env DISABLE_REGISTRATION | tr '[:upper:]' '[:lower:]')"
  if [[ "${GIN_M:-release}" != "release" || "${DIS_REG}" != "true" ]]; then
    report WARN "1.生产安全开关" "建议设置 GIN_MODE=release 与 DISABLE_REGISTRATION=true (当前: GIN_MODE=${GIN_M:-unset}, DISABLE_REGISTRATION=${DIS_REG:-unset})"
  else
    report PASS "1.生产安全开关" "GIN_MODE=release, DISABLE_REGISTRATION=true"
  fi
else
  report FAIL "1.环境变量文件" "未找到 ${ENV_FILE}（请先运行 ./scripts/init_customer.sh --production 生成）"
fi

# 2. 宿主机内存 / Swap 与磁盘空间
AVAIL_GB="$(df -BG "${REPO_ROOT}" 2>/dev/null | awk 'NR==2 {gsub(/G/,"",$4); print $4}')"
if [[ -n "${AVAIL_GB:-}" ]]; then
  if [[ "${AVAIL_GB}" -lt 10 ]]; then
    report WARN "2.宿主机磁盘空间" "可用空间仅 ${AVAIL_GB} GB（建议 ≥ 20 GB 以容纳文档与 14 天定时备份）"
  else
    report PASS "2.宿主机磁盘空间" "当前分区可用 ${AVAIL_GB} GB"
  fi
fi

if [[ -r /proc/meminfo ]]; then
  MEM_MB="$(awk '/^MemTotal:/ {printf "%d", $2/1024}' /proc/meminfo)"
  SWAP_MB="$(awk '/^SwapTotal:/ {printf "%d", $2/1024}' /proc/meminfo)"
  if [[ "${MEM_MB}" -le 4500 && "${SWAP_MB}" -lt 2048 ]]; then
    report WARN "2.宿主机内存与Swap" "内存 ${MEM_MB} MB 且 Swap 仅 ${SWAP_MB} MB（4G 机器强烈建议挂 4G Swap 防 OOM）"
  else
    report PASS "2.宿主机内存与Swap" "内存 ${MEM_MB} MB, Swap ${SWAP_MB} MB"
  fi
fi

# 3. Docker 容器运行状态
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
    report FAIL "3.核心容器状态" "未运行:${MISSING_REQ}"
  elif [[ -n "${MISSING_OPT}" ]]; then
    report WARN "3.容器运行状态" "5 个核心容器正常；可选扩展容器未运行:${MISSING_OPT}"
  else
    report PASS "3.容器运行状态" "全部 7 个核心与扩展容器均运行正常"
  fi
else
  report FAIL "3.Docker 引擎" "无法连接 Docker 引擎，请确认 dockerd 已启动"
fi

# 4. PostgreSQL + pgvector + 文档解析健康度
DB_USER="$(get_env DB_USER)"; DB_USER="${DB_USER:-postgres}"
DB_NAME="$(get_env DB_NAME)"; DB_NAME="${DB_NAME:-WeKnora}"
PG_VER="$(docker exec WeKnora-postgres psql -U "${DB_USER}" -d "${DB_NAME}" -t -A -c "SELECT extversion FROM pg_extension WHERE extname='vector';" 2>/dev/null | tr -d '\r\n')"
if [[ -n "${PG_VER}" ]]; then
  report PASS "4.PostgreSQL/pgvector" "连通正常，pgvector=${PG_VER}"
  FAIL_DOCS="$(docker exec WeKnora-postgres psql -U "${DB_USER}" -d "${DB_NAME}" -t -A -c "SELECT count(*) FROM knowledges WHERE parse_status='failed' AND deleted_at IS NULL;" 2>/dev/null | tr -d '\r\n')"
  if [[ "${FAIL_DOCS:-0}" -gt 0 ]]; then
    report WARN "4.知识库文档解析" "存在 ${FAIL_DOCS} 篇解析失败(failed)文档，建议检查重试"
  else
    report PASS "4.知识库文档解析" "无解析失败文档"
  fi
else
  report FAIL "4.PostgreSQL/pgvector" "无法连接 PostgreSQL 或未安装 pgvector 扩展"
fi

# 5. Redis 连通性与 AOF 持久化
REDIS_PASS="$(get_env REDIS_PASSWORD)"
if [[ -n "${REDIS_PASS}" ]]; then
  RPING="$(docker exec WeKnora-redis redis-cli -a "${REDIS_PASS}" --no-auth-warning PING 2>/dev/null | tr -d '\r\n')"
  RAOF="$(docker exec WeKnora-redis redis-cli -a "${REDIS_PASS}" --no-auth-warning CONFIG GET appendonly 2>/dev/null | tail -n 1 | tr -d '\r\n')"
else
  RPING="$(docker exec WeKnora-redis redis-cli PING 2>/dev/null | tr -d '\r\n')"
  RAOF="$(docker exec WeKnora-redis redis-cli CONFIG GET appendonly 2>/dev/null | tail -n 1 | tr -d '\r\n')"
fi
if [[ "${RPING}" == "PONG" ]]; then
  report PASS "5.Redis 队列与持久化" "PING=PONG, appendonly=${RAOF:-unknown}"
else
  report FAIL "5.Redis 队列与持久化" "Redis 不可达或密码不匹配"
fi

# 6. 本地 Ollama 服务（云端模式可通过 --cloud-only 跳过）
if [[ "${CLOUD_ONLY}" == "true" ]]; then
  report PASS "6.本地 Ollama 服务" "纯云端轻量模式（已跳过本地 Ollama 检测）"
elif curl -fsS --max-time 5 "${OLLAMA_URL}/api/tags" >/dev/null 2>&1; then
  report PASS "6.本地 Ollama 服务" "在线 (${OLLAMA_URL})"
else
  report WARN "6.本地 Ollama 服务" "未检测到本机 Ollama (${OLLAMA_URL})，纯云端模式可忽略（传 --cloud-only）"
fi

# 7. 容器化本地 ASR
if docker exec WeKnora-app python3 -c "import urllib.request,json; d=json.loads(urllib.request.urlopen('http://asr:9000/health',timeout=5).read().decode()); assert d.get('status')=='ok'" >/dev/null 2>&1; then
  report PASS "7.容器化本地 ASR" "内网 http://asr:9000 可达"
else
  report WARN "7.容器化本地 ASR" "WeKnora-asr 未运行或不可达（语音转写不可用）"
fi

# 8. 企微 Sidecar 与凭证卷
if docker exec WeKnora-app python3 -c "import urllib.request; assert '\"ok\"' in urllib.request.urlopen('http://wecom-cli:8766/health',timeout=5).read().decode()" >/dev/null 2>&1; then
  AUTH_CNT="$(docker exec WeKnora-wecom-cli sh -c 'ls -A /root/.wecom-cli 2>/dev/null | wc -l' 2>/dev/null | tr -d ' \r\n')"
  if [[ "${AUTH_CNT:-0}" -gt 0 ]]; then
    report PASS "8.企微 Sidecar/授权" "内网 http://wecom-cli:8766 正常，凭证卷已初始化 (${AUTH_CNT} 项)"
  else
    report WARN "8.企微 Sidecar/授权" "服务在线，但尚未执行 wecom-cli auth init 绑定企微凭证"
  fi
else
  report WARN "8.企微 Sidecar/授权" "WeKnora-wecom-cli 未运行或不可达"
fi

# 9. 涉密向量合规检查 + 云端出域直连
BAD_EMB="$(docker exec WeKnora-postgres psql -U "${DB_USER}" -d "${DB_NAME}" -t -A -c "SELECT kb.name FROM knowledge_bases kb JOIN kb_sensitivity ks ON ks.kb_id=kb.id JOIN models m ON m.id=kb.embedding_model_id WHERE kb.deleted_at IS NULL AND ks.level IN ('SENSITIVE','RESTRICTED') AND m.source <> 'local';" 2>/dev/null | tr -d '\r')"
if [[ -n "${BAD_EMB}" ]]; then
  report FAIL "9.涉密向量合规检查" "存在涉密/机密知识库误绑云端向量模型: ${BAD_EMB}"
else
  report PASS "9.涉密向量合规检查" "全部涉密/机密知识库均符合本地向量隔离要求"
fi

CLOUD_FLAG="$(get_env HYBRID_CLOUD_EGRESS_ENABLED | tr '[:upper:]' '[:lower:]')"
if [[ "${CLOUD_FLAG}" == "true" || "${CLOUD_FLAG}" == "1" ]]; then
  if docker exec WeKnora-app python3 -c "import socket,ssl; socket.gethostbyname('dashscope.aliyuncs.com'); s=ssl.create_default_context().wrap_socket(socket.create_connection(('dashscope.aliyuncs.com',443),timeout=8),server_hostname='dashscope.aliyuncs.com'); s.close()" >/dev/null 2>&1; then
    report PASS "9.云端模型网络直连" "容器直连 dashscope.aliyuncs.com:443 正常"
  else
    report FAIL "9.云端模型网络直连" "容器连接 dashscope.aliyuncs.com:443 失败"
  fi
else
  report PASS "9.混合部署出域模式" "纯私有本地模式（跳过云端域名检测）"
fi

# 10. HTTPS 反向代理与域名 TLS 检测
DOMAIN="$(get_env INFOHUB_DOMAIN)"
if [[ -n "${DOMAIN}" && "${DOMAIN}" != "kb.example.com" && "${DOMAIN}" != "localhost" ]]; then
  if docker ps --format '{{.Names}}' | grep -qx 'InfoHub-caddy'; then
    if curl -fsS --max-time 8 "https://${DOMAIN}/health" >/dev/null 2>&1; then
      report PASS "10.HTTPS与域名证书" "InfoHub-caddy 运行正常，https://${DOMAIN}/health 可达"
    else
      report WARN "10.HTTPS与域名证书" "InfoHub-caddy 已启动，但 https://${DOMAIN}/health 暂不可达（请确认 DNS 解析与 80/443 安全组）"
    fi
  else
    report WARN "10.HTTPS与域名证书" "已配置 INFOHUB_DOMAIN=${DOMAIN}，但未启动 InfoHub-caddy（请加 -f docker-compose.https.yml）"
  fi
else
  report WARN "10.HTTPS与域名证书" "尚未配置正式公网域名 INFOHUB_DOMAIN（公网部署与企微扫码免登需启用 HTTPS）"
fi

# 11. Linux 定时备份任务检查
if crontab -l 2>/dev/null | grep -q "backup_all.sh"; then
  report PASS "11.每日定时备份任务" "crontab 已配置 backup_all.sh 自动备份"
else
  report WARN "11.每日定时备份任务" "尚未安装定时备份，建议运行 ./scripts/install_backup_cron.sh"
fi

echo "======================================================================"
echo "  体检汇总: PASS=${PASS}  WARN=${WARN}  FAIL=${FAIL}"
echo "======================================================================"
[[ "${FAIL}" -eq 0 ]]
