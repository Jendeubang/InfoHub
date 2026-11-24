package docreview

import (
	"fmt"
	"time"
)

// validTransition 编码 SPEC §6.1 的状态转换表：(当前状态, 事件) → 目标状态。
var validTransition = map[string]string{
	StatusDraft + "|" + EventSubmitReview:   StatusInReview,
	StatusInReview + "|" + EventReject:      StatusDraft,
	StatusInReview + "|" + EventApprove:     StatusPublished,
	StatusPublished + "|" + EventExpire:     StatusExpired,
	StatusPublished + "|" + EventDeactivate: StatusExpired,
	StatusPublished + "|" + EventNewVersion: StatusSuperseded,
	StatusExpired + "|" + EventNewVersion:   StatusSuperseded,
	StatusExpired + "|" + EventArchive:      StatusArchived,
	StatusSuperseded + "|" + EventArchive:   StatusArchived,
}

// NextState 返回转换的目标状态；非法转换返回错误。
func NextState(from, event string) (string, error) {
	to, ok := validTransition[from+"|"+event]
	if !ok {
		return "", fmt.Errorf("invalid transition: %s --%s--> ?", from, event)
	}
	return to, nil
}

// validateGuard 在状态转换前校验 SPEC §6.1 的守卫条件。
func validateGuard(row *LifecycleRow, req TransitionRequest) error {
	switch req.Event {
	case EventSubmitReview:
		if row.DocNo == "" || row.DocVersion == "" || row.OwnerDeptID == nil {
			return fmt.Errorf("submit_review requires doc_no, version and owner_dept")
		}
	case EventReject:
		if req.Reason == "" {
			return fmt.Errorf("reject requires a reason")
		}
	case EventApprove:
		if req.EffectiveFrom == nil {
			return fmt.Errorf("approve requires effective_from")
		}
		// 审批人必须拥有归口部门的权限（首期单人审批）。
		if row.OwnerDeptID != nil && !containsDept(req.ActorDeptIDs, *row.OwnerDeptID) {
			return fmt.Errorf("approver lacks authority for owner dept %d", *row.OwnerDeptID)
		}
	case EventDeactivate:
		if req.Reason == "" {
			return fmt.Errorf("deactivate requires a reason")
		}
	case EventArchive:
		if row.EffectiveTo != nil && time.Since(*row.EffectiveTo) < 90*24*time.Hour {
			return fmt.Errorf("archive requires >90 days since expiry")
		}
	}
	return nil
}

func containsDept(ids []int64, target int64) bool {
	for _, id := range ids {
		if id == target {
			return true
		}
	}
	return false
}

// IsRetrievable 实现 SPEC-DG-01：仅 published 且在有效期内的文档可召回。
func IsRetrievable(row *LifecycleRow, today time.Time) bool {
	if row == nil || row.Status != StatusPublished {
		return false
	}
	if row.EffectiveFrom != nil && today.Before(*row.EffectiveFrom) {
		return false
	}
	if row.EffectiveTo != nil && today.After(*row.EffectiveTo) {
		return false
	}
	return true
}

// ExpiringSoon 支撑 DG-04 的「N 天内失效」筛选。
func ExpiringSoon(row *LifecycleRow, today time.Time, within time.Duration) bool {
	if row == nil || row.Status != StatusPublished || row.EffectiveTo == nil {
		return false
	}
	d := row.EffectiveTo.Sub(today)
	return d >= 0 && d <= within
}
