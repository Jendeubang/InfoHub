#!/usr/bin/env bash
# 企业知识中台 —— 安全恢复与隔离恢复演练脚本 (Linux / macOS)
# 用法：
#   ./scripts/restore_all.sh --backup-dir /var/backups/weknora/backup-20261211-023000 --drill-only
#   ./scripts/restore_all.sh --backup-dir /var/backups/weknora/backup-20261211-023000 --apply --confirm RESTORE-PRODUCTION
set -euo pipefail

BACKUP_DIR=""
DRILL_ONLY="true"
CONFIRM=""
DB_USER="postgres"
DB_NAME="WeKnora"

while [[ $# -gt 0 ]]; do
  case "$1" in
    --backup-dir) BACKUP_DIR="${2:-}"; shift 2 ;;
    --drill-only) DRILL_ONLY="true"; shift ;;
    --apply) DRILL_ONLY="false"; shift ;;
    --confirm) CONFIRM="${2:-}"; shift 2 ;;
    --db-user) DB_USER="${2:-postgres}"; shift 2 ;;
    --db-name) DB_NAME="${2:-WeKnora}"; shift 2 ;;
    -h|--help) sed -n '2,5p' "$0"; exit 0 ;;
    *) echo "[ERR] 未知参数: $1" >&2; exit 1 ;;
  esac
done

[[ -n "${BACKUP_DIR}" && -d "${BACKUP_DIR}" ]] || { echo "[ERR] 备份目录不存在: ${BACKUP_DIR}" >&2; exit 1; }
if [[ "${DRILL_ONLY}" != "true" && "${CONFIRM}" != "RESTORE-PRODUCTION" ]]; then
  echo "[ERR] 生产恢复必须显式传入 --confirm RESTORE-PRODUCTION" >&2
  exit 1
fi

echo "[1/4] 校验 SHA256SUMS.txt 完整性..."
(cd "${BACKUP_DIR}" && sha256sum -c SHA256SUMS.txt)

if [[ "${DRILL_ONLY}" == "true" ]]; then
  DRILL_DB="weknora_drill_$(date +%H%M%S)"
  TMP_DIR="$(mktemp -d)"
  cleanup() {
    docker exec WeKnora-postgres psql -U "${DB_USER}" -d postgres -c "DROP DATABASE IF EXISTS ${DRILL_DB} WITH (FORCE);" >/dev/null 2>&1 || true
    rm -rf "${TMP_DIR}"
  }
  trap cleanup EXIT

  echo "[2/4] 创建隔离库 ${DRILL_DB} 并执行 pg_restore..."
  docker exec WeKnora-postgres psql -U "${DB_USER}" -d postgres -v ON_ERROR_STOP=1 -c "CREATE DATABASE ${DRILL_DB};" >/dev/null
  docker exec WeKnora-postgres psql -U "${DB_USER}" -d "${DRILL_DB}" -v ON_ERROR_STOP=1 -c "CREATE EXTENSION IF NOT EXISTS vector;" >/dev/null
  docker exec -i WeKnora-postgres pg_restore -U "${DB_USER}" -d "${DRILL_DB}" --no-owner --no-privileges < "${BACKUP_DIR}/postgres.dump" || true

  python3 - "${BACKUP_DIR}/manifest.json" "${DB_USER}" "${DRILL_DB}" <<'PY'
import json, subprocess, sys
manifest_path, user, db = sys.argv[1:]
m = json.load(open(manifest_path, encoding="utf-8"))
for tbl, want in m.get("table_counts", {}).items():
    if want < 0: continue
    p = subprocess.run(["docker", "exec", "WeKnora-postgres", "psql", "-U", user, "-d", db, "-t", "-A", "-c", f"SELECT count(*) FROM {tbl};"], capture_output=True, text=True)
    got = int(p.stdout.strip()) if p.returncode == 0 and p.stdout.strip().isdigit() else -1
    if got != want:
        raise SystemExit(f"[FAIL] 表 {tbl} 行数不一致: 恢复={got}, 基线={want}")
    print(f"      [PASS] 表 {tbl:<30} 行数一致 ({got} 行)")
PY

  echo "[3/4] 临时解压校验文件存储卷..."
  mkdir -p "${TMP_DIR}/files" "${TMP_DIR}/wecom"
  tar -xzf "${BACKUP_DIR}/data-files.tar.gz" -C "${TMP_DIR}/files"
  echo "      [PASS] 文件存储卷解压文件数: $(find "${TMP_DIR}/files" -type f | wc -l)"

  if [[ -f "${BACKUP_DIR}/wecom-cli-config.tar.gz" ]]; then
    echo "[4/4] 临时解压校验企微凭证卷..."
    tar -xzf "${BACKUP_DIR}/wecom-cli-config.tar.gz" -C "${TMP_DIR}/wecom"
    echo "      [PASS] 企微凭证卷解压文件数: $(find "${TMP_DIR}/wecom" -type f | wc -l)"
  fi
  echo "[PASS] 隔离恢复演练全部通过（已自动清理临时库与目录）。"
  exit 0
fi

echo "[2/4] 停止 app 并恢复 PostgreSQL (${DB_NAME})..."
docker compose stop app
docker exec WeKnora-postgres psql -U "${DB_USER}" -d postgres -v ON_ERROR_STOP=1 -c "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = '${DB_NAME}' AND pid <> pg_backend_pid();" >/dev/null
docker exec WeKnora-postgres psql -U "${DB_USER}" -d postgres -v ON_ERROR_STOP=1 -c "DROP DATABASE IF EXISTS \"${DB_NAME}\";" >/dev/null
docker exec WeKnora-postgres psql -U "${DB_USER}" -d postgres -v ON_ERROR_STOP=1 -c "CREATE DATABASE \"${DB_NAME}\";" >/dev/null
docker exec WeKnora-postgres psql -U "${DB_USER}" -d "${DB_NAME}" -v ON_ERROR_STOP=1 -c "CREATE EXTENSION IF NOT EXISTS vector;" >/dev/null
docker exec -i WeKnora-postgres pg_restore -U "${DB_USER}" -d "${DB_NAME}" --no-owner --no-privileges < "${BACKUP_DIR}/postgres.dump" || true

echo "[3/4] 恢复文件存储卷与企微凭证卷..."
docker compose start app
docker exec WeKnora-app sh -c 'rm -rf /data/files/* /data/files/.[!.]* 2>/dev/null || true'
docker exec -i WeKnora-app tar -xzf - -C /data/files < "${BACKUP_DIR}/data-files.tar.gz"
if [[ -f "${BACKUP_DIR}/wecom-cli-config.tar.gz" ]] && docker ps --format '{{.Names}}' | grep -qx 'WeKnora-wecom-cli'; then
  docker exec WeKnora-wecom-cli sh -c 'rm -rf /root/.wecom-cli/* /root/.wecom-cli/.[!.]* 2>/dev/null || true'
  docker exec -i WeKnora-wecom-cli tar -xzf - -C /root/.wecom-cli < "${BACKUP_DIR}/wecom-cli-config.tar.gz"
fi

echo "[4/4] 重启服务..."
docker compose restart app wecom-cli || true
echo "[DONE] 生产全量恢复完成，请执行 ./scripts/preflight_check.sh 核验。"
