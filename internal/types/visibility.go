package types

// VisibilityLevel 是知识库可见性级别。
type VisibilityLevel string

const (
	VisibilityPublic    VisibilityLevel = "public"
	VisibilityDept      VisibilityLevel = "dept"
	VisibilityWhitelist VisibilityLevel = "whitelist"

	// DefaultVisibility 是未配置知识库的保守默认值（SPEC-AU-01）。
	// 检索守卫与管理 API 必须共用，避免两处默认值漂移。
	DefaultVisibility = VisibilityDept
)
