#!/usr/bin/env bash
# =============================================================================
# InfoHub CI 热更新产物高可靠上传脚本
#
# 模式 1（可选，极速）：配置 DEPLOY_COS_BUCKET / DEPLOY_COS_REGION /
#   DEPLOY_COS_SECRET_ID / DEPLOY_COS_SECRET_KEY 时，经腾讯云 COS 中转，
#   云主机内网拉取后立即删除临时对象。
# 模式 2（默认，零新 Secret）：优先使用 zstd 压缩（若双端均支持）并切分为 4 MB
#   分片，通过 4 并发 scp + SHA-256 校验实现真断点续传，远端校验合并后自动清理分片。
# =============================================================================
set -euo pipefail

STAGE_DIR="${1:?stage dir required}"
REMOTE_ARCHIVE="${2:?remote archive path required}"
SSH_HOST="${3:?ssh target user@host required}"
SSH_PORT="${4:?ssh port required}"
KEY_FILE="${5:?ssh key file required}"
shift 5
PACK_ITEMS=("$@")

if [[ "${#PACK_ITEMS[@]}" -eq 0 ]]; then
  echo "[ERR] No pack items supplied" >&2
  exit 1
fi

SSH_OPTS=(-4 -i "${KEY_FILE}" -p "${SSH_PORT}" -o BatchMode=yes -o StrictHostKeyChecking=accept-new -o ConnectTimeout=15 -o ServerAliveInterval=15 -o ServerAliveCountMax=3 -o TCPKeepAlive=yes)
SCP_OPTS=(-4 -i "${KEY_FILE}" -P "${SSH_PORT}" -o BatchMode=yes -o StrictHostKeyChecking=accept-new -o ConnectTimeout=15 -o ServerAliveInterval=15 -o ServerAliveCountMax=4 -o TCPKeepAlive=yes)

# 检测压缩算法（优先 zstd）
USE_ZSTD="false"
if [[ "${REMOTE_ARCHIVE}" == *.tar.zst ]] && command -v zstd >/dev/null 2>&1; then
  if ssh "${SSH_OPTS[@]}" "${SSH_HOST}" "command -v zstd >/dev/null 2>&1"; then
    USE_ZSTD="true"
  fi
fi

LOCAL_ARCHIVE="/tmp/infohub-ci-pack.tar.gz"
ACTUAL_REMOTE="${REMOTE_ARCHIVE}"
if [[ "${USE_ZSTD}" == "true" ]]; then
  LOCAL_ARCHIVE="/tmp/infohub-ci-pack.tar.zst"
  tar --zstd -cf "${LOCAL_ARCHIVE}" -C "${STAGE_DIR}" "${PACK_ITEMS[@]}"
else
  if [[ "${ACTUAL_REMOTE}" == *.tar.zst ]]; then
    ACTUAL_REMOTE="${ACTUAL_REMOTE%.tar.zst}.tar.gz"
  fi
  tar -czf "${LOCAL_ARCHIVE}" -C "${STAGE_DIR}" "${PACK_ITEMS[@]}"
fi

ARCHIVE_SIZE="$(du -h "${LOCAL_ARCHIVE}" | cut -f1)"
ARCHIVE_SHA="$(sha256sum "${LOCAL_ARCHIVE}" | awk '{print $1}')"
echo "[InfoHub][CI] Archive ready: ${LOCAL_ARCHIVE} (${ARCHIVE_SIZE}, zstd=${USE_ZSTD}, sha256=${ARCHIVE_SHA:0:12})"

cleanup_local() {
  rm -f "${LOCAL_ARCHIVE}"
  if [[ -n "${CHUNK_DIR:-}" && -d "${CHUNK_DIR}" ]]; then
    rm -rf "${CHUNK_DIR}"
  fi
}
trap cleanup_local EXIT

# -----------------------------------------------------------------------------
# 模式 1：腾讯云 COS 签名中转（可选）
# -----------------------------------------------------------------------------
if [[ -n "${DEPLOY_COS_BUCKET:-}" && -n "${DEPLOY_COS_REGION:-}" && -n "${DEPLOY_COS_SECRET_ID:-}" && -n "${DEPLOY_COS_SECRET_KEY:-}" ]]; then
  OBJECT_KEY="infohub-ci/$(basename "${ACTUAL_REMOTE}")-${ARCHIVE_SHA:0:8}"
  echo "[InfoHub][CI] Uploading via Tencent COS (${DEPLOY_COS_BUCKET}.${DEPLOY_COS_REGION})..."
  COS_URLS="$(python3 - "${LOCAL_ARCHIVE}" "${OBJECT_KEY}" <<'PY'
import hashlib, hmac, os, sys, time, urllib.request
from urllib.parse import quote

file_path, key = sys.argv[1], sys.argv[2]
bucket = os.environ["DEPLOY_COS_BUCKET"].strip()
region = os.environ["DEPLOY_COS_REGION"].strip()
sid = os.environ["DEPLOY_COS_SECRET_ID"].strip()
skey = os.environ["DEPLOY_COS_SECRET_KEY"].strip()
host = f"{bucket}.cos.{region}.myqcloud.com"
now = int(time.time())
key_time = f"{now - 60};{now + 900}"

def sign(method, uri):
    sign_key = hmac.new(skey.encode(), key_time.encode(), hashlib.sha1).hexdigest()
    http_str = f"{method.lower()}\n/{uri}\n\n\n"
    sha1_http = hashlib.sha1(http_str.encode()).hexdigest()
    str_to_sign = f"sha1\n{key_time}\n{sha1_http}\n"
    signature = hmac.new(sign_key.encode(), str_to_sign.encode(), hashlib.sha1).hexdigest()
    return (
        f"q-sign-algorithm=sha1&q-ak={sid}&q-sign-time={key_time}"
        f"&q-key-time={key_time}&q-header-list=&q-url-param-list=&q-signature={signature}"
    )

enc_key = quote(key, safe="/")
url = f"https://{host}/{enc_key}"
with open(file_path, "rb") as f:
    data = f.read()
req = urllib.request.Request(url, data=data, method="PUT")
req.add_header("Authorization", sign("PUT", key))
req.add_header("Content-Length", str(len(data)))
with urllib.request.urlopen(req, timeout=300) as resp:
    if resp.status not in (200, 204):
        raise RuntimeError(f"COS PUT failed: {resp.status}")

get_url = f"https://{host}/{enc_key}?{sign('GET', key)}"
del_url = f"https://{host}/{enc_key}?{sign('DELETE', key)}"
print(get_url)
print(del_url)
PY
)"
  GET_URL="$(printf '%s\n' "${COS_URLS}" | sed -n '1p')"
  DEL_URL="$(printf '%s\n' "${COS_URLS}" | sed -n '2p')"
  ssh "${SSH_OPTS[@]}" "${SSH_HOST}" bash -s -- "${GET_URL}" "${DEL_URL}" "${ACTUAL_REMOTE}" "${ARCHIVE_SHA}" <<'REMOTE_COS'
set -euo pipefail
GET_URL="$1"
DEL_URL="$2"
DEST="$3"
EXPECT_SHA="$4"
curl -fsSL --retry 3 --max-time 300 -o "${DEST}" "${GET_URL}"
ACTUAL_SHA="$(sha256sum "${DEST}" | awk '{print $1}')"
curl -fsS -X DELETE --max-time 30 "${DEL_URL}" >/dev/null || true
if [[ "${ACTUAL_SHA}" != "${EXPECT_SHA}" ]]; then
  rm -f "${DEST}"
  echo "[ERR] COS archive SHA-256 mismatch: expected=${EXPECT_SHA} actual=${ACTUAL_SHA}" >&2
  exit 1
fi
echo "COS_TRANSFER_OK ${DEST}"
REMOTE_COS
  echo "UPLOADED_ARCHIVE=${ACTUAL_REMOTE}"
  exit 0
fi

# -----------------------------------------------------------------------------
# 模式 2：4 MB 分片 + 4 并发 SCP + 远端哈希断点续传
# -----------------------------------------------------------------------------
CHUNK_DIR="$(mktemp -d /tmp/infohub-chunks.XXXXXX)"
REMOTE_CHUNK_DIR="/tmp/infohub-chunks-${ARCHIVE_SHA:0:12}"
split -b 4m -d -a 4 "${LOCAL_ARCHIVE}" "${CHUNK_DIR}/part_"
(cd "${CHUNK_DIR}" && sha256sum part_* > manifest.sha256)

TOTAL_PARTS="$(find "${CHUNK_DIR}" -maxdepth 1 -name 'part_*' | wc -l | tr -d ' ')"
echo "[InfoHub][CI] Uploading ${TOTAL_PARTS} chunk(s) (4MB each, concurrency=4)..."

ssh "${SSH_OPTS[@]}" "${SSH_HOST}" "mkdir -p '${REMOTE_CHUNK_DIR}'"
scp "${SCP_OPTS[@]}" "${CHUNK_DIR}/manifest.sha256" "${SSH_HOST}:${REMOTE_CHUNK_DIR}/manifest.sha256"

# 查询远端已通过 SHA-256 校验的分片，支持真断点续传
REMOTE_VERIFIED="$(ssh "${SSH_OPTS[@]}" "${SSH_HOST}" "cd '${REMOTE_CHUNK_DIR}' && sha256sum -c manifest.sha256 2>/dev/null | awk -F: '/: OK\$/{print \$1}' || true")"

TODO_PARTS=()
while IFS= read -r part_name; do
  if ! printf '%s\n' "${REMOTE_VERIFIED}" | grep -qx "${part_name}"; then
    TODO_PARTS+=("${part_name}")
  fi
done < <(find "${CHUNK_DIR}" -maxdepth 1 -name 'part_*' -printf '%f\n' | sort)

echo "[InfoHub][CI] Remaining chunks to upload: ${#TODO_PARTS[@]}/${TOTAL_PARTS}"

export CHUNK_DIR REMOTE_CHUNK_DIR SSH_HOST
export SSH_OPTS_STR="${SSH_OPTS[*]}"
export SCP_OPTS_STR="${SCP_OPTS[*]}"

if [[ "${#TODO_PARTS[@]}" -gt 0 ]]; then
  printf '%s\n' "${TODO_PARTS[@]}" | xargs -P 4 -I {} bash -c '
    set -euo pipefail
    read -r -a SSH_OPTS <<< "${SSH_OPTS_STR}"
    read -r -a SCP_OPTS <<< "${SCP_OPTS_STR}"
    part_name="$1"
    local_file="${CHUNK_DIR}/${part_name}"
    local_sha="$(sha256sum "${local_file}" | awk "{print \$1}")"
    for attempt in 1 2 3; do
      if timeout 90 scp "${SCP_OPTS[@]}" "${local_file}" "${SSH_HOST}:${REMOTE_CHUNK_DIR}/${part_name}"; then
        remote_sha="$(ssh "${SSH_OPTS[@]}" "${SSH_HOST}" "sha256sum \"${REMOTE_CHUNK_DIR}/${part_name}\" | awk '\''{print \$1}'\''" 2>/dev/null || true)"
        if [[ "${remote_sha}" == "${local_sha}" ]]; then
          echo "[OK] ${part_name}"
          exit 0
        fi
      fi
      sleep $((attempt * 2))
    done
    echo "[ERR] ${part_name} failed after 3 attempts" >&2
    exit 1
  ' _ {}
fi

ssh "${SSH_OPTS[@]}" "${SSH_HOST}" bash -s -- "${REMOTE_CHUNK_DIR}" "${ACTUAL_REMOTE}" "${ARCHIVE_SHA}" <<'REMOTE_MERGE'
set -euo pipefail
CHUNK_DIR="$1"
DEST="$2"
EXPECT_SHA="$3"
cd "${CHUNK_DIR}"
sha256sum -c manifest.sha256 >/dev/null
cat part_* > "${DEST}"
rm -rf "${CHUNK_DIR}"
ACTUAL_SHA="$(sha256sum "${DEST}" | awk '{print $1}')"
if [[ "${ACTUAL_SHA}" != "${EXPECT_SHA}" ]]; then
  rm -f "${DEST}"
  echo "[ERR] Merged archive SHA-256 mismatch: expected=${EXPECT_SHA} actual=${ACTUAL_SHA}" >&2
  exit 1
fi
echo "MERGED_OK ${DEST}"
REMOTE_MERGE

echo "UPLOADED_ARCHIVE=${ACTUAL_REMOTE}"
