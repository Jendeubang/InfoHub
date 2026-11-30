package chatpipeline

import "github.com/Tencent/WeKnora/internal/types"

// permissionEvidenceMinScore 是“有权资料确实支撑当前问题”的最低分。
// 低于该分说明检索只是关键词层面的弱相关，不能据以回答；在已经发生
// 可见性拒绝的情况下，应直接返回权限话术而不是让模型从弱资料里发挥。
const permissionEvidenceMinScore = 0.3

// hasHighConfidenceEvidence 判断本轮是否有足够可信的有权检索证据。
// 只看 RerankResult：它是同一查询下的跨文档可比分数。MergeResult 可能来自
// 关键词召回的原始分数（量纲不同），在 rerank 失败时会把无关文档误判成
// 高置信，从而掩盖真正的“无权限”原因。
func hasHighConfidenceEvidence(chatManage *types.ChatManage) bool {
	if chatManage == nil {
		return false
	}
	for _, result := range chatManage.RerankResult {
		if result != nil && result.Score >= permissionEvidenceMinScore {
			return true
		}
	}
	return false
}
