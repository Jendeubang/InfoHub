#!/usr/bin/env bash
# 企业知识中台 —— Linux 宿主机 Ollama systemd 开机自启配置脚本
# 用法：sudo bash scripts/setup_ollama_autostart.sh
set -euo pipefail

OLLAMA_HOST_VAL="${OLLAMA_HOST:-0.0.0.0:11434}"
DROPIN_DIR="/etc/systemd/system/ollama.service.d"
DROPIN_FILE="${DROPIN_DIR}/weknora.conf"

if ! command -v systemctl >/dev/null 2>&1; then
  echo "[ERR] 当前系统不支持 systemd" >&2
  exit 1
fi

mkdir -p "${DROPIN_DIR}"
cat > "${DROPIN_FILE}" <<EOF
[Service]
Environment="OLLAMA_HOST=${OLLAMA_HOST_VAL}"
Restart=always
RestartSec=5
EOF

systemctl daemon-reload
systemctl enable ollama
systemctl restart ollama

sleep 2
curl -fsS http://127.0.0.1:11434/api/tags >/dev/null
echo "[OK] Ollama systemd 开机自启已生效 (OLLAMA_HOST=${OLLAMA_HOST_VAL})"
