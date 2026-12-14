// Package registry 提供企业知识中台的可插拔模块装配与版本能力矩阵。
//
// 所有客户共享同一套二进制与镜像，通过 WEKNORA_EDITION（版本预设）与
// FEATURE_<MODULE>_ENABLED（单模块精准覆写）决定启用的扩展模块：
//   - 未启用的模块不注册路由、不向前端暴露能力位（前后端联动 Fail-Closed）；
//   - 任何核心内核能力（知识库、检索、问答、RBAC、基础审计）不受开关影响。
package registry

import (
	"os"
	"strings"
)

// Edition 定义产品发行档位。
type Edition string

const (
	// EditionStandard 标准基础版：仅保留 Core 知识库、基础问答与 Open API 开放网关。
	EditionStandard Edition = "standard"
	// EditionEnterprise 企业版（默认）：开启文档治理、群聊沉淀、混合部署、监控与批量导入；二期能力默认关闭。
	EditionEnterprise Edition = "enterprise"
	// EditionRegulated 强合规政企版：开启全部企业治理能力并强化审计与双控要求。
	EditionRegulated Edition = "regulated"
)

// 标准扩展模块名常量。
const (
	ModDocGovernance = "doc_governance"
	ModChatCapture   = "chat_capture"
	ModHybridRouting = "hybrid_routing"
	ModObservability = "observability"
	ModBatchImport   = "batch_import"
	ModOpenAPI        = "open_api"
	ModWecomWorkspace = "wecom_workspace"
	ModLexiangSync    = "lexiang_sync"
	ModImageSearch    = "image_search"
)

// ResolveEdition 解析当前部署的发行档位（优先 INFOHUB_EDITION，兼容旧变量），非法或留空时回退 enterprise。
func ResolveEdition() Edition {
	raw := strings.ToLower(strings.TrimSpace(os.Getenv("INFOHUB_EDITION")))
	if raw == "" {
		raw = strings.ToLower(strings.TrimSpace(os.Getenv("WEKNORA_EDITION")))
	}
	switch Edition(raw) {
	case EditionStandard:
		return EditionStandard
	case EditionRegulated:
		return EditionRegulated
	case EditionEnterprise, "":
		return EditionEnterprise
	default:
		return EditionEnterprise
	}
}

// moduleEnvKey 返回模块的环境变量覆写名，例如 doc_governance → FEATURE_DOC_GOVERNANCE_ENABLED。
func moduleEnvKey(name string) string {
	return "FEATURE_" + strings.ToUpper(strings.TrimSpace(name)) + "_ENABLED"
}

// editionDefault 返回某版本档位下该模块的默认开关状态。
func editionDefault(ed Edition, name string) bool {
	switch name {
	case ModLexiangSync, ModImageSearch, ModWecomWorkspace:
		// 二期能力与企微办公空间插件包默认关闭，需按客户采购清单显式开启 FEATURE_*_ENABLED=true。
		return false
	case ModOpenAPI:
		// 数据中台开放网关在所有发行档位默认开启，可通过 FEATURE_OPEN_API_ENABLED=false 关闭。
		return true
	case ModDocGovernance, ModChatCapture, ModHybridRouting, ModObservability, ModBatchImport:
		return ed == EditionEnterprise || ed == EditionRegulated
	default:
		return false
	}
}

// ModuleEnabled 综合「单模块环境变量覆写 > 版本档位预设」计算模块是否启用。
func ModuleEnabled(name string) bool {
	if raw, ok := os.LookupEnv(moduleEnvKey(name)); ok {
		v := strings.TrimSpace(strings.ToLower(raw))
		if v != "" {
			return v == "true" || v == "1" || v == "yes"
		}
	}
	return editionDefault(ResolveEdition(), name)
}
