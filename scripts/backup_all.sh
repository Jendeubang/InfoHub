#!/usr/bin/env bash
# 企业知识中台 —— 全量定时备份脚本 (Linux / macOS)
# 用法：
#   ./scripts/backup_all.sh --backup-root /var/backups/weknora --retention-days 14
#   ./scripts/backup_all.sh --install-cron --backup-root /var/backups/weknora --cron-time "30 2 * * *"
set -euo pipefail

BACKUP_ROOT="/var/backups/weknora"
RETENTION_DAYS=14
DB_USER="postgres"
DB_NAME="WeKnora"
INSTALL_CRON="false"
CRON_EXPR="30 2 * * *"
ALERT_ENDPOINT="${WEKNORA_OPS_ALERT_URL:-http://127.0.0.1:8080/api/v1/ext/ops/notify-alert}"
REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"

notify_backup_failure() {
  local rc=$?
  local line_no="${1:-unknown}"
  local tok="${WEKNORA_WECOM_SIDECAR_TOKEN:-}"
  if [[ -z "${tok}" && -f "${REPO_ROOT}/.env" ]]; then
    tok="$(grep -E '^WEKNORA_WECOM_SIDECAR_TOKEN=' "${REPO_ROOT}/.env" | head -n1 | cut -d= -f2- | tr -d '\r\"'\'' ')"
  fi
  if [[ -n "${tok}" ]]; then
    curl -sS --max-time 8 -X POST "${ALERT_ENDPOINT}" \
      -H "Content-Type: application/json" \
      -H "X-Ops-Token: ${tok}" \
      -d "{\"level\":\"critical\",\"category\":\"backup\",\"title\":\"Linux 每日全量定时备份失败\",\"detail\":\"脚本在第 ${line_no} 行退出 (exit=${rc})，目标目录=${SNAP_DIR:-$BACKUP_ROOT}\",\"action_hint\":\"请登录服务器检查磁盘空间与 Docker 容器状态并重试 backup_all.sh。\"}" >/dev/null 2>&1 || true
  fi
  exit "${rc}"
}
trap 'notify_backup_failure $LINENO' ERR

while [[ $# -gt 0 ]]; do
  case "$1" in
    --backup-root) BACKUP_ROOT="${2:-}"; shift 2 ;;
    --retention-days) RETENTION_DAYS="${2:-14}"; shift 2 ;;
    --db-user) DB_USER="${2:-postgres}"; shift 2 ;;
    --db-name) DB_NAME="${2:-WeKnora}"; shift 2 ;;
    --install-cron) INSTALL_CRON="true"; shift ;;
    --cron-time) CRON_EXPR="${2:-30 2 * * *}"; shift 2 ;;
    -h|--help) sed -n '2,5p' "$0"; exit 0 ;;
    *) echo "[ERR] 未知参数: $1" >&2; exit 1 ;;
  esac
done

SCRIPT_PATH="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)/$(basename "${BASH_SOURCE[0]}")"
if [[ "${INSTALL_CRON}" == "true" ]]; then
  CRON_LINE="${CRON_EXPR} ${SCRIPT_PATH} --backup-root '${BACKUP_ROOT}' --retention-days ${RETENTION_DAYS} --db-user '${DB_USER}' --db-name '${DB_NAME}' >> '${BACKUP_ROOT}/backup.log' 2>&1"
  mkdir -p "${BACKUP_ROOT}"
  (crontab -l 2>/dev/null | grep -Fv "${SCRIPT_PATH}" || true; echo "${CRON_LINE}") | crontab -
  echo "[OK] 已安装每日定时备份 crontab: ${CRON_LINE}"
  exit 0
fi

TS="$(date +%Y%m%d-%H%M%S)"
SNAP_DIR="${BACKUP_ROOT}/backup-${TS}"
mkdir -p "${SNAP_DIR}"

echo "======================================================================"
echo "  企业知识中台 —— 开始执行全量备份 -> ${SNAP_DIR}"
echo "======================================================================"

echo "[1/4] 备份 PostgreSQL (${DB_NAME})..."
docker exec WeKnora-postgres pg_dump -U "${DB_USER}" -d "${DB_NAME}" --format=custom --no-owner --no-privileges > "${SNAP_DIR}/postgres.dump"
[[ -s "${SNAP_DIR}/postgres.dump" ]] || { echo "[FAIL] postgres.dump 为空" >&2; exit 1; }

echo "[2/4] 备份文件存储卷 (WeKnora-app:/data/files)..."
docker exec WeKnora-app tar -czf - -C /data/files . > "${SNAP_DIR}/data-files.tar.gz"
FILES_CNT="$(docker exec WeKnora-app sh -c 'find /data/files -type f 2>/dev/null | wc -l' | tr -d ' \r\n')"

WECOM_BACKED="false"
WECOM_CNT=0
if docker ps --format '{{.Names}}' | grep -qx 'WeKnora-wecom-cli'; then
  echo "[3/4] 备份企微凭证卷 (WeKnora-wecom-cli:/root/.wecom-cli)..."
  docker exec WeKnora-wecom-cli tar -czf - -C /root/.wecom-cli . > "${SNAP_DIR}/wecom-cli-config.tar.gz"
  WECOM_CNT="$(docker exec WeKnora-wecom-cli sh -c 'find /root/.wecom-cli -type f 2>/dev/null | wc -l' | tr -d ' \r\n')"
  WECOM_BACKED="true"
else
  echo "[3/4] 跳过企微凭证卷（WeKnora-wecom-cli 未运行）"
fi

echo "[4/4] 生成校验清单与清理过期备份..."
(cd "${SNAP_DIR}" && sha256sum postgres.dump data-files.tar.gz $([[ "${WECOM_BACKED}" == "true" ]] && echo wecom-cli-config.tar.gz) > SHA256SUMS.txt)

python3 - "${SNAP_DIR}" "${DB_USER}" "${DB_NAME}" "${FILES_CNT}" "${WECOM_BACKED}" "${WECOM_CNT}" <<'PY'
import json, subprocess, sys, datetime
snap, user, db, files_cnt, wc_ok, wc_cnt = sys.argv[1:]
tables = ["knowledge_bases", "knowledges", "chunks", "doc_lifecycle", "wecom_workspace_sync_items", "chat_capture_period_archives", "observability_traces"]
counts = {}
for t in tables:
    p = subprocess.run(["docker", "exec", "WeKnora-postgres", "psql", "-U", user, "-d", db, "-t", "-A", "-c", f"SELECT count(*) FROM {t};"], capture_output=True, text=True)
    counts[t] = int(p.stdout.strip()) if p.returncode == 0 and p.stdout.strip().isdigit() else -1
with open(f"{snap}/manifest.json", "w", encoding="utf-8") as f:
    json.dump({
        "created_at": datetime.datetime.now(datetime.timezone.utc).isoformat(),
        "db_name": db, "db_user": user, "table_counts": counts,
        "data_files_count": int(files_cnt), "wecom_cli_backed": wc_ok == "true", "wecom_cli_files": int(wc_cnt),
    }, f, ensure_ascii=False, indent=2)
PY

if [[ "${RETENTION_DAYS}" -gt 0 ]]; then
  find "${BACKUP_ROOT}" -maxdepth 1 -type d -name "backup-*" -mtime +"${RETENTION_DAYS}" -exec rm -rf {} +
fi

echo "[DONE] 全量备份完成: ${SNAP_DIR}"
echo "       可运行隔离恢复演练: ./scripts/restore_all.sh --backup-dir '${SNAP_DIR}' --drill-only"
