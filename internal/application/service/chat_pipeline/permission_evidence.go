package chatpipeline

import "github.com/Tencent/WeKnora/internal/types"

const (
	// permissionEvidenceMinScore 是“有权资料确实支撑当前问题”的最低 Rerank 分。
	permissionEvidenceMinScore = 0.3
	// permissionVectorFallbackMinScore 在未配置 Rerank 或混合路由跳过远程 Rerank 时，
	// 用更高的向量相似度门槛兜底，避免误杀合法的高置信度有权结果，同时继续阻挡弱关键词误判。
	permissionVectorFallbackMinScore = 0.55
)

// hasHighConfidenceEvidence 判断本轮是否有足够可信的有权检索证据。
// 优先采用跨文档可比的 RerankResult；若本轮无 RerankResult（未配置或因密级跳过远程 Rerank），
// 仅对高分向量/融合召回（Score >= 0.55）放行，防止无 Rerank 部署下合法知识库被误杀。
func hasHighConfidenceEvidence(chatManage *types.ChatManage) bool {
	if chatManage == nil {
		return false
	}
	if len(chatManage.RerankResult) > 0 {
		for _, result := range chatManage.RerankResult {
			if result != nil && result.Score >= permissionEvidenceMinScore {
				return true
			}
		}
		return false
	}
	candidates := chatManage.MergeResult
	if len(candidates) == 0 {
		candidates = chatManage.SearchResult
	}
	for _, result := range candidates {
		if result != nil && result.Score >= permissionVectorFallbackMinScore {
			return true
		}
	}
	return false
}
