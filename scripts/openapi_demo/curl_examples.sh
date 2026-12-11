#!/usr/bin/env bash
# 企业知识中台 Open API (/api/open/v1/*) curl 调用速查示例
# 使用前请先替换环境变量：
#   export WEKNORA_OPENAPI_URL="http://127.0.0.1:8080"
#   export WEKNORA_API_KEY="sk-your-tenant-api-key"
#   export WEKNORA_KB_ID="your-kb-uuid"
#   export WEKNORA_ACTING_USER="zhangsan"   # 企微 userid 或本地 user_id（可选）
set -euo pipefail

BASE_URL="${WEKNORA_OPENAPI_URL:-http://127.0.0.1:8080}"
API_KEY="${WEKNORA_API_KEY:?请设置环境变量 WEKNORA_API_KEY}"
KB_ID="${WEKNORA_KB_ID:?请设置环境变量 WEKNORA_KB_ID}"
ACTING_USER="${WEKNORA_ACTING_USER:-}"

echo "=== 1. 获取 OpenAPI 3.0.3 规范 ==="
curl -fsS "${BASE_URL}/api/open/v1/spec" | head -c 300; echo ""

echo "=== 2. 查询授权知识库列表 ==="
curl -fsS -H "X-API-Key: ${API_KEY}" \
  "${BASE_URL}/api/open/v1/knowledge-bases"; echo ""

echo "=== 3. 幂等写入/更新业务文档 (JSON) ==="
curl -fsS -X POST "${BASE_URL}/api/open/v1/documents" \
  -H "X-API-Key: ${API_KEY}" \
  -H "Content-Type: application/json" \
  -d "{
    \"kb_id\": \"${KB_ID}\",
    \"external_id\": \"ERP-DEMO-001\",
    \"source_system\": \"erp_demo\",
    \"title\": \"ERP-采购退料作业指引\",
    \"format\": \"md\",
    \"sensitivity_level\": \"INTERNAL\",
    \"content\": \"# 采购退料作业指引\\n\\n来料检验不合格时，IQC 须在 24 小时内开具不合格品评审单并同步 ERP 退料申请。\"
  }"; echo ""

echo "=== 4. 纯知识召回（可选透传员工身份） ==="
ACTING_HEADER=()
if [[ -n "${ACTING_USER}" ]]; then
  ACTING_HEADER=(-H "X-Acting-User-ID: ${ACTING_USER}")
fi
curl -fsS -X POST "${BASE_URL}/api/open/v1/retrieve" \
  -H "X-API-Key: ${API_KEY}" \
  "${ACTING_HEADER[@]}" \
  -H "Content-Type: application/json" \
  -d "{
    \"query\": \"来料检验不合格多久内开具不合格品评审单？\",
    \"knowledge_base_ids\": [\"${KB_ID}\"],
    \"top_k\": 5
  }"; echo ""

echo "=== 5. 托管知识问答（同步 JSON） ==="
curl -fsS -X POST "${BASE_URL}/api/open/v1/ask" \
  -H "X-API-Key: ${API_KEY}" \
  "${ACTING_HEADER[@]}" \
  -H "Content-Type: application/json" \
  -d "{
    \"query\": \"来料检验不合格怎么处理？\",
    \"knowledge_base_ids\": [\"${KB_ID}\"],
    \"stream\": false
  }"; echo ""

echo "=== 6. 按 external_id 级联删除文档 ==="
curl -fsS -X DELETE "${BASE_URL}/api/open/v1/documents/by-external/ERP-DEMO-001?kb_id=${KB_ID}" \
  -H "X-API-Key: ${API_KEY}"; echo ""
