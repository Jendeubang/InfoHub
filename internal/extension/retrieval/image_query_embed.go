package retrieval

import (
	"context"
)

// imageQueryEmbedder 是上游 chat_pipeline 用来探测「能否编码查询图片」的可选接口。
// 上游刻意不把它放进 interfaces.KnowledgeBaseService，而是用类型断言——
// 这样只实现文本检索的 adapter/测试桩仍然可以编译。
//
// 问题：本项目的 GuardService 用「嵌入接口」的方式装饰 KnowledgeBaseService，
// 接口嵌入只能转发接口里声明过的方法。GetQueryImageEmbedding 不在接口里，
// 所以装饰后这个方法就丢了，chat_pipeline 的断言失败，以图搜图直接报
// "this deployment cannot embed a query image"。
//
// 这里显式实现该方法并透传给内层服务，恢复上游能力。
// 注意：查询图片不涉及检索结果过滤，权限守卫的逻辑（scope/lifecycle）
// 仍由 HybridSearch 阶段的 apply() 统一执行，这里不需要重复过滤。
func (g *GuardService) GetQueryImageEmbedding(
	ctx context.Context, kbID string, img []byte,
) ([]float32, error) {
	if embedder, ok := g.KnowledgeBaseService.(interface {
		GetQueryImageEmbedding(context.Context, string, []byte) ([]float32, error)
	}); ok {
		return embedder.GetQueryImageEmbedding(ctx, kbID, img)
	}
	return nil, errImageQueryUnsupported
}

// errImageQueryUnsupported 内层服务不支持图片查询时的明确错误，
// 不使用静默降级（上游要求：图片查询失败必须报错，不能退回文本搜索）。
var errImageQueryUnsupported = &ImageQueryUnsupportedError{}

// ImageQueryUnsupportedError 表示内层知识库服务不支持图片查询向量化。
type ImageQueryUnsupportedError struct{}

func (e *ImageQueryUnsupportedError) Error() string {
	return "this deployment cannot embed a query image"
}
