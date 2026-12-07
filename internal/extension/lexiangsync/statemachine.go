package lexiangsync

// allowedTransitions is the authoritative eight-state machine. The empty
// source state represents "new". blocked/denied/dead require an explicit
// replay to return to pending; automatic workers never move them to syncing.
var allowedTransitions = map[State]map[State]bool{
	"": {
		StatePending: true,
	},
	StatePending: {
		StateSyncing: true,
		StateSkipped: true,
		StateBlocked: true,
	},
	StateSyncing: {
		StateSynced:  true,
		StateSkipped: true,
		StateFailed:  true,
		StateBlocked: true,
		StateDenied:  true,
		StateDead:    true,
	},
	StateFailed: {
		StatePending: true,
		StateDead:    true,
	},
	StateSkipped: {
		StatePending: true,
	},
	StateSynced: {
		StatePending: true,
	},
	StateBlocked: {
		StateDenied:  true,
		StatePending: true,
	},
	StateDenied: {
		StatePending: true,
	},
	StateDead: {
		StatePending: true,
	},
}

// CanTransition reports whether from -> to is legal.
func CanTransition(from, to State) bool {
	return allowedTransitions[from][to]
}

// IsTerminal reports compliance/technical terminal states. synced and
// skipped are re-enterable by a new source version or replay, so they are
// intentionally not treated as immutable terminals here.
func IsTerminal(s State) bool {
	switch s {
	case StateDenied, StateDead:
		return true
	default:
		return false
	}
}

// ResultForState maps a business state to the result enum persisted on the
// job/state row. "skipped" is a state and never a result.
func ResultForState(s State) Result {
	switch s {
	case StateSynced:
		return ResultSuccess
	case StateBlocked:
		return ResultBlocked
	case StateDenied:
		return ResultDenied
	case StateFailed, StateDead:
		return ResultFailed
	default:
		return ResultNone
	}
}
