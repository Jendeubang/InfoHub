package handler

import (
	"net/http"
	"os"
	"strings"

	"github.com/Tencent/WeKnora/internal/extension/registry"
	"github.com/gin-gonic/gin"
)

// BrandingConfig 描述运行时可动态下发的白标品牌信息，实现「单一镜像零代码贴牌交付」。
type BrandingConfig struct {
	Name           string `json:"name"`
	KnowledgeBase  string `json:"knowledge_base"`
	PageTitle      string `json:"page_title"`
	Description    string `json:"description"`
	LogoURL        string `json:"logo_url,omitempty"`
	FaviconURL     string `json:"favicon_url,omitempty"`
	Copyright      string `json:"copyright,omitempty"`
	SupportContact string `json:"support_contact,omitempty"`
	Edition        string `json:"edition"`
}

func envOrDefault(keys []string, fallback string) string {
	for _, key := range keys {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			return v
		}
	}
	return fallback
}

// ResolveRuntimeBranding 从环境变量解析当前部署的品牌配置（优先 INFOHUB_BRAND_*，兼容旧变量）。
func ResolveRuntimeBranding() BrandingConfig {
	name := envOrDefault([]string{"INFOHUB_BRAND_NAME", "WEKNORA_BRAND_NAME"}, "InfoHub")
	kbName := envOrDefault([]string{"INFOHUB_BRAND_KB_NAME", "WEKNORA_BRAND_KB_NAME"}, "InfoHub 知识库")
	pageTitle := envOrDefault([]string{"INFOHUB_BRAND_PAGE_TITLE", "WEKNORA_BRAND_PAGE_TITLE"}, name)
	desc := envOrDefault([]string{"INFOHUB_BRAND_DESCRIPTION", "WEKNORA_BRAND_DESCRIPTION"}, "InfoHub 企业知识中台与智能问答助手")
	support := envOrDefault([]string{"INFOHUB_BRAND_SUPPORT_CONTACT", "WEKNORA_BRAND_SUPPORT_CONTACT", "WEKNORA_FALLBACK_CONTACT"}, "")
	return BrandingConfig{
		Name:           name,
		KnowledgeBase:  kbName,
		PageTitle:      pageTitle,
		Description:    desc,
		LogoURL:        envOrDefault([]string{"INFOHUB_BRAND_LOGO_URL", "WEKNORA_BRAND_LOGO_URL"}, ""),
		FaviconURL:     envOrDefault([]string{"INFOHUB_BRAND_FAVICON_URL", "WEKNORA_BRAND_FAVICON_URL"}, ""),
		Copyright:      envOrDefault([]string{"INFOHUB_BRAND_COPYRIGHT", "WEKNORA_BRAND_COPYRIGHT"}, ""),
		SupportContact: support,
		Edition:        string(registry.ResolveEdition()),
	}
}

// GetBranding 返回当前部署的运行时白标配置（公开只读端点，登录前即可拉取）。
func (h *SystemHandler) GetBranding(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    ResolveRuntimeBranding(),
	})
}
