package handler

import "context"

// DocumentGuard 在「按 ID 读取文档」的 handler 边界做可选权限校验。
// 与检索 guard 复用同一套部门可见性 + 生命周期规则（SPEC-AU-01 / DG-01）。
// nil = 不做额外校验（保持上游行为）。
type DocumentGuard interface {
	Check(ctx context.Context, kbID, knowledgeID string) error
}

var globalDocumentGuard DocumentGuard

// SetDocumentGuard 注册按 ID 读取守卫；nil 表示禁用。
func SetDocumentGuard(g DocumentGuard) { globalDocumentGuard = g }

// GetDocumentGuard 返回已注册的守卫，或 nil。
func GetDocumentGuard() DocumentGuard { return globalDocumentGuard }
