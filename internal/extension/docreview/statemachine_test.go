package docreview

import (
	"testing"
	"time"
)

func TestTransitions(t *testing.T) {
	cases := []struct{ from, event, want string }{
		{StatusDraft, EventSubmitReview, StatusInReview},
		{StatusInReview, EventReject, StatusDraft},
		{StatusInReview, EventApprove, StatusPublished},
		{StatusPublished, EventExpire, StatusExpired},
		{StatusPublished, EventNewVersion, StatusSuperseded},
		{StatusExpired, EventArchive, StatusArchived},
	}
	for _, c := range cases {
		got, err := NextState(c.from, c.event)
		if err != nil || got != c.want {
			t.Errorf("%s--%s: got %s err=%v want %s", c.from, c.event, got, err, c.want)
		}
	}
	if _, err := NextState(StatusDraft, EventApprove); err == nil {
		t.Error("draft->approve should be invalid")
	}
}

func TestGuards(t *testing.T) {
	dept := int64(2)
	row := &LifecycleRow{DocNo: "WI-QA-012", DocVersion: "A1", OwnerDeptID: &dept}

	if err := validateGuard(row, TransitionRequest{Event: EventSubmitReview}); err != nil {
		t.Errorf("submit with all fields should pass: %v", err)
	}
	bad := &LifecycleRow{DocVersion: "A1", OwnerDeptID: &dept}
	if err := validateGuard(bad, TransitionRequest{Event: EventSubmitReview}); err == nil {
		t.Error("submit without doc_no should fail")
	}
	now := time.Now()
	if err := validateGuard(row, TransitionRequest{Event: EventApprove}); err == nil {
		t.Error("approve without effective_from should fail")
	}
	if err := validateGuard(row, TransitionRequest{Event: EventApprove, EffectiveFrom: &now}); err == nil {
		t.Error("approve without dept authority should fail")
	}
	ok := validateGuard(row, TransitionRequest{
		Event: EventApprove, EffectiveFrom: &now, ActorDeptIDs: []int64{2},
	})
	if ok != nil {
		t.Errorf("approve with authority should pass: %v", ok)
	}
}

func TestIsRetrievable(t *testing.T) {
	now := time.Now()
	past, future := now.Add(-24*time.Hour), now.Add(24*time.Hour)

	if !IsRetrievable(&LifecycleRow{Status: StatusPublished}, now) {
		t.Error("published no dates should be retrievable")
	}
	if IsRetrievable(&LifecycleRow{Status: StatusDraft}, now) {
		t.Error("draft must not be retrievable")
	}
	if IsRetrievable(&LifecycleRow{Status: StatusSuperseded}, now) {
		t.Error("superseded must not be retrievable")
	}
	if IsRetrievable(&LifecycleRow{Status: StatusPublished, EffectiveFrom: &future}, now) {
		t.Error("future effective_from must not be retrievable")
	}
	if IsRetrievable(&LifecycleRow{Status: StatusPublished, EffectiveTo: &past}, now) {
		t.Error("past effective_to must not be retrievable")
	}
	if !IsRetrievable(&LifecycleRow{Status: StatusPublished, EffectiveFrom: &past, EffectiveTo: &future}, now) {
		t.Error("in-validity published should be retrievable")
	}
}

func TestParseFilename(t *testing.T) {
	no, ver, eff := ParseFilename("WI-QA-012_A1_20260101_外观不良判定标准.md")
	if no != "WI-QA-012" || ver != "A1" || eff == nil || eff.Format("2006-01-02") != "2026-01-01" {
		t.Errorf("parse failed: %s %s %v", no, ver, eff)
	}
}
