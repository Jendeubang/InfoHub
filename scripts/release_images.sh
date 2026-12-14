#!/usr/bin/env bash
# InfoHub 企业知识中台 —— 镜像构建、腾讯云 TCR 推送与离线导出/导入脚本 (Linux / macOS)
# 用法示例：
#   ./scripts/release_images.sh build
#   ./scripts/release_images.sh push-tcr --registry ccr.ccs.tencentyun.com/xiaozhifeng [--include-base]
#   ./scripts/release_images.sh export [--include-base]
#   ./scripts/release_images.sh load --archive dist-images/infohub-0.1.4-custom-images.tar.gz
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
REPO_ROOT="$(cd "${SCRIPT_DIR}/.." && pwd)"

ACTION="${1:-}"
shift || true

VERSION=""
LOCAL_PREFIX="infohub"
REGISTRY_PREFIX=""
OUTPUT_DIR="${REPO_ROOT}/dist-images"
ARCHIVE_PATH=""
INCLUDE_BASE="false"
WITH_ANYDOC="0"
SKIP_BUILD="false"

while [[ $# -gt 0 ]]; do
  case "$1" in
    --version) VERSION="${2:-}"; shift 2 ;;
    --local-prefix) LOCAL_PREFIX="${2:-infohub}"; shift 2 ;;
    --registry|--registry-prefix) REGISTRY_PREFIX="${2:-}"; shift 2 ;;
    --output-dir) OUTPUT_DIR="${2:-}"; shift 2 ;;
    --archive) ARCHIVE_PATH="${2:-}"; shift 2 ;;
    --include-base) INCLUDE_BASE="true"; shift ;;
    --with-anydoc) WITH_ANYDOC="1"; shift ;;
    --skip-build) SKIP_BUILD="true"; shift ;;
    -h|--help) sed -n '2,8p' "$0"; exit 0 ;;
    *) echo "[ERR] 未知参数: $1" >&2; exit 1 ;;
  esac
done

if [[ -z "${ACTION}" ]]; then
  sed -n '2,8p' "$0"
  exit 1
fi

cd "${REPO_ROOT}"

if [[ -z "${VERSION}" ]]; then
  if [[ -f "${REPO_ROOT}/VERSION" ]]; then
    VERSION="$(tr -d '\r\n ' < "${REPO_ROOT}/VERSION")"
  else
    VERSION="0.1.4"
  fi
fi

COMMIT_ID="$(git rev-parse --short HEAD 2>/dev/null || echo unknown)"
BUILD_TIME="$(date -Iseconds)"

CUSTOM_REPOS=("infohub-ui" "infohub-app" "infohub-asr" "infohub-wecom-cli")
BASE_SOURCES=(
  "wechatopenai/weknora-docreader:0.9.0"
  "paradedb/paradedb:v0.25.11-pg17"
  "redis:7.0-alpine"
  "caddy:2.8-alpine"
)
BASE_MIRRORS=(
  "infohub-docreader:0.9.0"
  "paradedb:v0.25.11-pg17"
  "redis:7.0-alpine"
  "caddy:2.8-alpine"
)

build_custom_images() {
  echo "======================================================================"
  echo "  InfoHub 构建自研镜像: ${LOCAL_PREFIX}/infohub-*:${VERSION} (commit=${COMMIT_ID})"
  echo "======================================================================"
  INFOHUB_IMAGE_PREFIX="${LOCAL_PREFIX}" \
  INFOHUB_VERSION="${VERSION}" \
  VERSION_ARG="${VERSION}" \
  COMMIT_ID_ARG="${COMMIT_ID}" \
  VITE_FRONTEND_COMMIT="${COMMIT_ID}" \
  BUILD_TIME_ARG="${BUILD_TIME}" \
  WITH_ANYDOC="${WITH_ANYDOC}" \
    docker compose --profile asr --profile wecom-cli build frontend app asr wecom-cli

  echo "[OK] 自研镜像构建完成："
  for repo in "${CUSTOM_REPOS[@]}"; do
    echo "  - ${LOCAL_PREFIX}/${repo}:${VERSION}"
  done
}

ensure_image() {
  local ref="$1"
  if ! docker image inspect "${ref}" >/dev/null 2>&1; then
    echo "[INFO] 本地缺少镜像 ${ref}，尝试拉取..."
    docker pull "${ref}"
  fi
}

case "${ACTION}" in
  build)
    build_custom_images
    ;;

  push-tcr)
    if [[ -z "${REGISTRY_PREFIX}" ]]; then
      echo "[ERR] push-tcr 必须指定 --registry，例如: ccr.ccs.tencentyun.com/xiaozhifeng" >&2
      exit 1
    fi
    REG_CLEAN="${REGISTRY_PREFIX%/}"
    [[ "${SKIP_BUILD}" == "true" ]] || build_custom_images

    echo "======================================================================"
    echo "  推送镜像到 TCR: ${REG_CLEAN}"
    echo "======================================================================"
    for repo in "${CUSTOM_REPOS[@]}"; do
      src="${LOCAL_PREFIX}/${repo}:${VERSION}"
      dst="${REG_CLEAN}/${repo}:${VERSION}"
      ensure_image "${src}"
      echo "[TAG & PUSH] ${src} -> ${dst}"
      docker tag "${src}" "${dst}"
      docker push "${dst}"
    done

    if [[ "${INCLUDE_BASE}" == "true" ]]; then
      for idx in "${!BASE_SOURCES[@]}"; do
        src="${BASE_SOURCES[$idx]}"
        dst="${REG_CLEAN}/${BASE_MIRRORS[$idx]}"
        ensure_image "${src}"
        echo "[TAG & PUSH BASE] ${src} -> ${dst}"
        docker tag "${src}" "${dst}"
        docker push "${dst}"
      done
    fi

    echo ""
    echo "[OK] 推送完成！请在服务器 .env 配置："
    echo "  INFOHUB_IMAGE_PREFIX=${REG_CLEAN}"
    echo "  INFOHUB_VERSION=${VERSION}"
    [[ "${INCLUDE_BASE}" == "true" ]] && echo "  DOCREADER_IMAGE=${REG_CLEAN}/infohub-docreader:0.9.0"
    ;;

  export)
    [[ "${SKIP_BUILD}" == "true" ]] || build_custom_images
    mkdir -p "${OUTPUT_DIR}"
    IMAGES=()
    for repo in "${CUSTOM_REPOS[@]}"; do
      ref="${LOCAL_PREFIX}/${repo}:${VERSION}"
      ensure_image "${ref}"
      IMAGES+=("${ref}")
    done
    SUFFIX="custom"
    if [[ "${INCLUDE_BASE}" == "true" ]]; then
      SUFFIX="full"
      for src in "${BASE_SOURCES[@]}"; do
        ensure_image "${src}"
        IMAGES+=("${src}")
      done
    fi

    OUT_FILE="${OUTPUT_DIR}/infohub-${VERSION}-${SUFFIX}-images.tar.gz"
    echo "======================================================================"
    echo "  导出离线镜像包 (${#IMAGES[@]} 个镜像) -> ${OUT_FILE}"
    echo "======================================================================"
    docker save "${IMAGES[@]}" | gzip -c > "${OUT_FILE}"
    (cd "${OUTPUT_DIR}" && sha256sum "$(basename "${OUT_FILE}")" > SHA256SUMS.txt)
    SIZE_H="$(du -h "${OUT_FILE}" | awk '{print $1}')"
    echo "[OK] 导出完成: ${OUT_FILE} (${SIZE_H})"
    echo "[OK] 校验文件: ${OUTPUT_DIR}/SHA256SUMS.txt"
    ;;

  load)
    if [[ -z "${ARCHIVE_PATH}" || ! -f "${ARCHIVE_PATH}" ]]; then
      echo "[ERR] 请通过 --archive 指定存在的离线镜像包 (.tar / .tar.gz)" >&2
      exit 1
    fi
    ARCH_DIR="$(cd "$(dirname "${ARCHIVE_PATH}")" && pwd)"
    ARCH_BASE="$(basename "${ARCHIVE_PATH}")"
    if [[ -f "${ARCH_DIR}/SHA256SUMS.txt" ]] && grep -q "${ARCH_BASE}" "${ARCH_DIR}/SHA256SUMS.txt"; then
      echo "[INFO] 校验 SHA-256 完整性..."
      (cd "${ARCH_DIR}" && grep "${ARCH_BASE}" SHA256SUMS.txt | sha256sum -c -)
    fi
    echo "[INFO] 正在导入离线镜像: ${ARCHIVE_PATH} ..."
    if [[ "${ARCHIVE_PATH}" == *.gz ]]; then
      gunzip -c "${ARCHIVE_PATH}" | docker load
    else
      docker load -i "${ARCHIVE_PATH}"
    fi
    echo "[OK] 离线镜像导入完成！可执行 docker images | grep infohub 检查。"
    ;;

  *)
    echo "[ERR] 不支持的操作: ${ACTION}（可选: build / push-tcr / export / load）" >&2
    exit 1
    ;;
esac
