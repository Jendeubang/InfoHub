package types

// 图片 OCR 阈值共享常量。
// 入库异步路径（image_multimodal）与当场问答路径（temporary_document_parse）
// 共用这些语义，避免同一张图在两条路径得到不同结论。
const (
	// ImageOCRSufficientRunes：OCR 结果达到该字数即认为文本足够，
	// 无需再跑 VLM caption。
	ImageOCRSufficientRunes = 32

	// ImageLowTextRunes：文档正文（忽略图片 markdown）低于该字数视为
	// 扫描件/图片型文档，进入 VLM OCR 回退。
	ImageLowTextRunes = 200

	// ImageOCRMaxPages：单篇扫描文档最多送 VLM 的页数。
	ImageOCRMaxPages = 8

	// ImageOCRConcurrency：VLM OCR 并发上限。
	ImageOCRConcurrency = 8
)
