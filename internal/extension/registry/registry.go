package registry

import "github.com/gin-gonic/gin"

// Module 定义可插拔扩展模块的标准装配契约。
type Module interface {
	Name() string
	CapabilityKey() string
	Enabled() bool
	RegisterRoutes(v1 *gin.RouterGroup)
}

// FuncModule 是轻量函数式模块适配器，便于现有 internal/extension/* 包零侵入接入。
type FuncModule struct {
	ModuleName     string
	Capability     string
	IsEnabled      bool
	RouteRegistrar func(v1 *gin.RouterGroup)
}

func (m FuncModule) Name() string          { return m.ModuleName }
func (m FuncModule) CapabilityKey() string { return m.Capability }
func (m FuncModule) Enabled() bool         { return m.IsEnabled }
func (m FuncModule) RegisterRoutes(v1 *gin.RouterGroup) {
	if m.IsEnabled && m.RouteRegistrar != nil {
		m.RouteRegistrar(v1)
	}
}

// ModuleStatus 用于向运维接口与启动日志暴露各扩展模块的最终生效状态。
type ModuleStatus struct {
	Name          string `json:"name"`
	CapabilityKey string `json:"capability_key"`
	Enabled       bool   `json:"enabled"`
}

// Registry 管理所有已声明的可插拔扩展模块。
type Registry struct {
	edition Edition
	modules []Module
	byName  map[string]Module
}

// NewRegistry 创建扩展模块注册表。
func NewRegistry(modules ...Module) *Registry {
	reg := &Registry{
		edition: ResolveEdition(),
		modules: make([]Module, 0, len(modules)),
		byName:  make(map[string]Module, len(modules)),
	}
	for _, m := range modules {
		if m == nil {
			continue
		}
		reg.modules = append(reg.modules, m)
		reg.byName[m.Name()] = m
	}
	return reg
}

// Edition 返回当前生效的发行档位。
func (r *Registry) Edition() Edition {
	if r == nil {
		return ResolveEdition()
	}
	return r.edition
}

// IsEnabled 查询指定模块最终是否启用。
func (r *Registry) IsEnabled(name string) bool {
	if r == nil {
		return ModuleEnabled(name)
	}
	if m, ok := r.byName[name]; ok {
		return m.Enabled()
	}
	return false
}

// RegisterAllRoutes 仅挂载已启用模块的路由，关闭的模块绝不注册任何 HTTP 入口。
func (r *Registry) RegisterAllRoutes(v1 *gin.RouterGroup) {
	if r == nil || v1 == nil {
		return
	}
	for _, m := range r.modules {
		if m.Enabled() {
			m.RegisterRoutes(v1)
		}
	}
}

// Snapshot 返回全部模块的生效状态清单。
func (r *Registry) Snapshot() []ModuleStatus {
	if r == nil {
		return nil
	}
	out := make([]ModuleStatus, 0, len(r.modules))
	for _, m := range r.modules {
		out = append(out, ModuleStatus{
			Name:          m.Name(),
			CapabilityKey: m.CapabilityKey(),
			Enabled:       m.Enabled(),
		})
	}
	return out
}
