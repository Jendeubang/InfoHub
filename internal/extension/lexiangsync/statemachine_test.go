package lexiangsync

import "testing"

func TestStateMachineAllowedTransitions(t *testing.T) {
	allowed := []struct{ from, to State }{
		{"", StatePending},
		{StatePending, StateSyncing},
		{StatePending, StateSkipped},
		{StatePending, StateBlocked},
		{StateSyncing, StateSynced},
		{StateSyncing, StateSkipped},
		{StateSyncing, StateFailed},
		{StateSyncing, StateBlocked},
		{StateSyncing, StateDenied},
		{StateSyncing, StateDead},
		{StateFailed, StatePending},
		{StateFailed, StateDead},
		{StateBlocked, StateDenied},
		{StateBlocked, StatePending},
		{StateDenied, StatePending},
		{StateDead, StatePending},
		{StateSynced, StatePending},
	}
	for _, tc := range allowed {
		if !CanTransition(tc.from, tc.to) {
			t.Errorf("expected transition %q -> %q to be allowed", tc.from, tc.to)
		}
	}
}

func TestStateMachineForbiddenTransitions(t *testing.T) {
	forbidden := []struct{ from, to State }{
		{"", StateSynced},
		{StatePending, StateSynced},
		{StateDenied, StateSyncing},
		{StateDead, StateSyncing},
		{StateBlocked, StateSyncing},
		{StateSynced, StateFailed},
	}
	for _, tc := range forbidden {
		if CanTransition(tc.from, tc.to) {
			t.Errorf("expected transition %q -> %q to be forbidden", tc.from, tc.to)
		}
	}
}

func TestStateMachineRejectsDeprecatedNames(t *testing.T) {
	for _, s := range []State{"running", "success", "deny", "SKIPPED"} {
		if err := ValidateState(s); err == nil {
			t.Errorf("ValidateState(%q) should fail", s)
		}
	}
	for _, s := range []State{StatePending, StateSyncing, StateSynced, StateFailed,
		StateSkipped, StateBlocked, StateDenied, StateDead} {
		if err := ValidateState(s); err != nil {
			t.Errorf("ValidateState(%q) failed: %v", s, err)
		}
	}
}

func TestStateMachineResultMapping(t *testing.T) {
	cases := map[State]Result{
		StateSynced:  ResultSuccess,
		StateBlocked: ResultBlocked,
		StateDenied:  ResultDenied,
		StateDead:    ResultFailed,
		StateSkipped: ResultNone,
		StateFailed:  ResultFailed,
		StateSyncing: ResultNone,
	}
	for state, want := range cases {
		if got := ResultForState(state); got != want {
			t.Errorf("ResultForState(%q) = %q, want %q", state, got, want)
		}
	}
	if !IsTerminal(StateDenied) || !IsTerminal(StateDead) || IsTerminal(StateBlocked) {
		t.Fatal("denied/dead must be terminal; blocked must stay intermediate")
	}
}

func TestVersionComparisonIsDecimal(t *testing.T) {
	if CompareVersion("9", "10") >= 0 {
		t.Fatal("decimal compare must treat 10 as newer than 9")
	}
	if CompareVersion("", "0") != 0 {
		t.Fatal("empty version should resolve to zero")
	}
	if _, err := ParseVersion("v12"); err == nil {
		t.Fatal("non-decimal version must be rejected")
	}
}
