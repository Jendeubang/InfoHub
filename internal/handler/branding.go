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

func envOrDefault(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

// ResolveRuntimeBranding 从环境变量解析当前部署的品牌配置，缺省值与前端默认中文品牌保持一致。
func ResolveRuntimeBranding() BrandingConfig {
	name := envOrDefault("WEKNORA_BRAND_NAME", "企业知识助手")
	kbName := envOrDefault("WEKNORA_BRAND_KB_NAME", "企业知识库")
	pageTitle := envOrDefault("WEKNORA_BRAND_PAGE_TITLE", name)
	desc := envOrDefault("WEKNORA_BRAND_DESCRIPTION", "企业知识中台与智能问答助手")
	support := strings.TrimSpace(os.Getenv("WEKNORA_BRAND_SUPPORT_CONTACT"))
	if support == "" {
		support = strings.TrimSpace(os.Getenv("WEKNORA_FALLBACK_CONTACT"))
	}
	return BrandingConfig{
		Name:           name,
		KnowledgeBase:  kbName,
		PageTitle:      pageTitle,
		Description:    desc,
		LogoURL:        strings.TrimSpace(os.Getenv("WEKNORA_BRAND_LOGO_URL")),
		FaviconURL:     strings.TrimSpace(os.Getenv("WEKNORA_BRAND_FAVICON_URL")),
		Copyright:      strings.TrimSpace(os.Getenv("WEKNORA_BRAND_COPYRIGHT")),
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
