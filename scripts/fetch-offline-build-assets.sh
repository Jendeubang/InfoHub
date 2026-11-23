#!/usr/bin/env bash
# 本地二次开发：拉取构建所需的离线依赖（国内网络环境）
#
# 上游 .gitignore 明确忽略 packages/protoc-*.zip（体积/许可原因），
# 但国内网络无法在 Docker 构建时从 GitHub releases 下载，因此预置到本地。
# 本脚本只下载构建依赖，不修改任何上游源码。
#
# 用法（在项目根目录）：
#   bash scripts/fetch-offline-build-assets.sh
#
# 下载内容：
#   packages/protoc-3.19.4-linux-x86_64.zip   (~1.7MB)
#   packages/grpc_health_probe-linux-amd64    (~11MB)

set -euo pipefail
cd "$(dirname "$0")/.."

PROXY="${GHPROXY:-https://gh-proxy.com}"
BASE="https://github.com"

fetch() {
    local url="$1" dest="$2" expect_min="$3"
    if [ -f "$dest" ] && [ "$(stat -c%s "$dest" 2>/dev/null || echo 0)" -gt "$expect_min" ]; then
        echo "[skip] $dest already present"
        return
    fi
    echo "[fetch] $dest"
    curl -fL --retry 3 --max-time 300 -o "$dest" "${PROXY}/${url}"
    # Basic sanity: real files are much larger than error pages
    local size
    size=$(stat -c%s "$dest" 2>/dev/null || echo 0)
    if [ "$size" -lt "$expect_min" ]; then
        echo "[ERROR] $dest too small (${size}B), likely a proxy error page. Delete and retry with a different GHPROXY." >&2
        rm -f "$dest"
        return 1
    fi
    echo "[ok] $dest (${size} bytes)"
}

fetch \
    "${BASE}/protocolbuffers/protobuf/releases/download/v3.19.4/protoc-3.19.4-linux-x86_64.zip" \
    "packages/protoc-3.19.4-linux-x86_64.zip" \
    1000000

fetch \
    "${BASE}/grpc-ecosystem/grpc-health-probe/releases/download/v0.4.24/grpc_health_probe-linux-amd64" \
    "packages/grpc_health_probe-linux-amd64" \
    5000000

echo "Done. Now run: docker compose build app frontend docreader"
