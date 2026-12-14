#!/usr/bin/env bash
# InfoHub 企业知识中台 —— Linux 每日定时备份一键安装与管理脚本
# 用法示例：
#   ./scripts/install_backup_cron.sh                                    # 安装每日 02:30 定时备份，保留 14 天
#   ./scripts/install_backup_cron.sh --backup-root /data/backups/infohub --retention-days 30 --cron "0 3 * * *"
#   ./scripts/install_backup_cron.sh --test-now                         # 安装后立即执行一次全量备份验证
#   ./scripts/install_backup_cron.sh --test-now --drill                 # 安装后立即备份并做一次隔离恢复演练
#   ./scripts/install_backup_cron.sh --status                           # 查看当前定时任务与最近备份快照
#   ./scripts/install_backup_cron.sh --uninstall                        # 卸载定时备份任务
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"
BACKUP_SCRIPT="${SCRIPT_DIR}/backup_all.sh"
RESTORE_SCRIPT="${SCRIPT_DIR}/restore_all.sh"
ENV_FILE="${REPO_ROOT}/.env"

BACKUP_ROOT="/var/backups/infohub"
RETENTION_DAYS=14
CRON_EXPR="30 2 * * *"
DB_USER=""
DB_NAME=""
ACTION="install"
TEST_NOW="false"
RUN_DRILL="false"

while [[ $# -gt 0 ]]; do
  case "$1" in
    --backup-root) BACKUP_ROOT="${2:-}"; shift 2 ;;
    --retention-days) RETENTION_DAYS="${2:-14}"; shift 2 ;;
    --cron|--cron-time) CRON_EXPR="${2:-30 2 * * *}"; shift 2 ;;
    --db-user) DB_USER="${2:-}"; shift 2 ;;
    --db-name) DB_NAME="${2:-}"; shift 2 ;;
    --env) ENV_FILE="${2:-}"; shift 2 ;;
    --test-now) TEST_NOW="true"; shift ;;
    --drill) RUN_DRILL="true"; shift ;;
    --status) ACTION="status"; shift ;;
    --uninstall) ACTION="uninstall"; shift ;;
    -h|--help) sed -n '2,10p' "$0"; exit 0 ;;
    *) echo "[ERR] 未知参数: $1" >&2; exit 1 ;;
  esac
done

get_env() {
  local key="$1"
  [[ -f "${ENV_FILE}" ]] || return 0
  grep -E "^[[:space:]]*${key}=" "${ENV_FILE}" | tail -n 1 | cut -d'=' -f2- | tr -d '\r' | sed -E 's/^["'\'']|["'\'']$//g'
}

[[ -z "${DB_USER}" ]] && DB_USER="$(get_env DB_USER)"
[[ -z "${DB_NAME}" ]] && DB_NAME="$(get_env DB_NAME)"
DB_USER="${DB_USER:-postgres}"
DB_NAME="${DB_NAME:-WeKnora}"

if ! command -v crontab >/dev/null 2>&1; then
  echo "[ERR] 未找到 crontab 命令，请先安装 cron（Debian/Ubuntu: apt install -y cron；CentOS/OpenCloudOS: dnf install -y cronie && systemctl enable --now crond）" >&2
  exit 1
fi

case "${ACTION}" in
  status)
    echo "======================================================================"
    echo "  InfoHub 定时备份状态检查"
    echo "======================================================================"
    echo "[1] 当前 crontab 规则："
    crontab -l 2>/dev/null | grep -F "backup_all.sh" || echo "  (未安装)"
    echo ""
    echo "[2] 最近备份快照 (${BACKUP_ROOT})："
    if [[ -d "${BACKUP_ROOT}" ]]; then
      ls -lhdt "${BACKUP_ROOT}"/backup-* 2>/dev/null | head -n 10 || echo "  (暂无快照)"
    else
      echo "  (目录尚未创建)"
    fi
    echo ""
    echo "[3] 最近备份日志 (${BACKUP_ROOT}/backup.log)："
    if [[ -f "${BACKUP_ROOT}/backup.log" ]]; then
      tail -n 20 "${BACKUP_ROOT}/backup.log"
    else
      echo "  (暂无日志)"
    fi
    exit 0
    ;;

  uninstall)
    (crontab -l 2>/dev/null | grep -Fv "${BACKUP_SCRIPT}" || true) | crontab -
    echo "[OK] 已移除 InfoHub 定时备份 crontab 任务（未删除历史备份文件 ${BACKUP_ROOT}）"
    exit 0
    ;;

  install)
    [[ -f "${BACKUP_SCRIPT}" ]] || { echo "[ERR] 未找到 ${BACKUP_SCRIPT}" >&2; exit 1; }

    # 统一补齐常用运维脚本的可执行权限
    chmod +x "${BACKUP_SCRIPT}" "${RESTORE_SCRIPT}" \
      "${SCRIPT_DIR}/preflight_check.sh" \
      "${SCRIPT_DIR}/release_images.sh" \
      "${SCRIPT_DIR}/init_customer.sh" 2>/dev/null || true

    mkdir -p "${BACKUP_ROOT}"

    # 检查 cron 守护进程状态（仅提醒，不阻断）
    if command -v systemctl >/dev/null 2>&1; then
      if ! systemctl is-active --quiet cron 2>/dev/null && ! systemctl is-active --quiet crond 2>/dev/null; then
        echo "[WARN] 检测到系统 cron/crond 服务未运行，请执行: sudo systemctl enable --now cron (或 crond)"
      fi
    fi

    CRON_TAG="# infohub-daily-backup"
    CRON_CMD="PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin ${BACKUP_SCRIPT} --backup-root '${BACKUP_ROOT}' --retention-days ${RETENTION_DAYS} --db-user '${DB_USER}' --db-name '${DB_NAME}' >> '${BACKUP_ROOT}/backup.log' 2>&1"
    CRON_LINE="${CRON_EXPR} ${CRON_CMD} ${CRON_TAG}"

    (crontab -l 2>/dev/null | grep -Fv "${BACKUP_SCRIPT}" | grep -Fv "${CRON_TAG}" || true; echo "${CRON_LINE}") | crontab -

    echo "======================================================================"
    echo "  [OK] InfoHub Linux 定时备份已安装成功"
    echo "======================================================================"
    echo "  - 执行周期 : ${CRON_EXPR}（默认每天凌晨 02:30）"
    echo "  - 备份目录 : ${BACKUP_ROOT}（滚动保留 ${RETENTION_DAYS} 天）"
    echo "  - 数据库   : ${DB_NAME} (user=${DB_USER})"
    echo "  - 日志路径 : ${BACKUP_ROOT}/backup.log"
    echo "  - 查看状态 : ./scripts/install_backup_cron.sh --status"

    if [[ "${TEST_NOW}" == "true" ]]; then
      echo ""
      echo "[INFO] 正在立即执行一次全量备份验证..."
      "${BACKUP_SCRIPT}" --backup-root "${BACKUP_ROOT}" --retention-days "${RETENTION_DAYS}" --db-user "${DB_USER}" --db-name "${DB_NAME}"
      if [[ "${RUN_DRILL}" == "true" && -x "${RESTORE_SCRIPT}" ]]; then
        LATEST_SNAP="$(ls -dt "${BACKUP_ROOT}"/backup-* 2>/dev/null | head -n 1)"
        if [[ -n "${LATEST_SNAP}" ]]; then
          echo ""
          echo "[INFO] 正在执行隔离恢复演练 (--drill-only): ${LATEST_SNAP} ..."
          "${RESTORE_SCRIPT}" --backup-dir "${LATEST_SNAP}" --db-user "${DB_USER}" --db-name "${DB_NAME}" --drill-only
        fi
      fi
    fi
    ;;
esac
