package docreview

import (
	"fmt"
	"time"
)

// validTransition encodes SPEC §6.1: (from, event) -> to.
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

// NextState returns the target state for a transition, or an error if invalid.
func NextState(from, event string) (string, error) {
	to, ok := validTransition[from+"|"+event]
	if !ok {
		return "", fmt.Errorf("invalid transition: %s --%s--> ?", from, event)
	}
	return to, nil
}

// validateGuard checks the SPEC §6.1 guard conditions before a transition.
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
		// Approver must have the owner department in scope (single-person approval).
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

// IsRetrievable implements SPEC-DG-01: only published AND within validity.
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

// ExpiringSoon supports DG-04's "30 days to expiry" filter.
func ExpiringSoon(row *LifecycleRow, today time.Time, within time.Duration) bool {
	if row == nil || row.Status != StatusPublished || row.EffectiveTo == nil {
		return false
	}
	d := row.EffectiveTo.Sub(today)
	return d >= 0 && d <= within
}
