package retrieval

// deptTree helpers for ancestor-chain authorization (SPEC-AU-02, T-13).
// Pure functions — no DB dependency, unit-testable with arbitrary depth.

// DeptNode is the minimal shape needed from wecom_department.
type DeptNode struct {
	ID       int64
	ParentID int64
}

// Grant is one kb_dept_grant row.
type DeptGrant struct {
	DeptID          int64
	IncludeChildren bool
}

// AncestorsOf returns deptID plus every ancestor up to the root, in order
// from self -> parent -> grandparent ... Cycle-safe (malformed data won't loop).
func AncestorsOf(deptID int64, nodes []DeptNode) []int64 {
	parentOf := make(map[int64]int64, len(nodes))
	for _, n := range nodes {
		parentOf[n.ID] = n.ParentID
	}
	out := make([]int64, 0, 8)
	seen := make(map[int64]bool)
	cur := deptID
	for cur != 0 && !seen[cur] {
		seen[cur] = true
		out = append(out, cur)
		parent, ok := parentOf[cur]
		if !ok {
			break
		}
		cur = parent
	}
	return out
}

// DeptAuthorized implements SPEC-AU-02:
//   - direct grant to any of the user's departments => allowed
//   - grant with include_children on ANY ancestor of a user's dept => allowed
//   - arbitrary depth (grandparent, great-grandparent, ...)
//
// usedDeptIDs are the user's departments; allNodes is the complete department
// tree; grants are the KB's grant rows.
func DeptAuthorized(usedDeptIDs []int64, allNodes []DeptNode, grants []DeptGrant) bool {
	// Build lookup: deptID -> whether an ancestor grant covers it.
	direct := make(map[int64]bool)
	inheritedParents := make(map[int64]bool)
	for _, g := range grants {
		if g.IncludeChildren {
			inheritedParents[g.DeptID] = true
		} else {
			direct[g.DeptID] = true
		}
	}

	for _, userDept := range usedDeptIDs {
		if direct[userDept] {
			return true
		}
		// Walk the full ancestor chain (self excluded from inherited check:
		// "include_children" means descendants, a direct self-grant is above).
		chain := AncestorsOf(userDept, allNodes)
		for i, ancestor := range chain {
			if i == 0 {
				continue
			}
			if inheritedParents[ancestor] {
				return true
			}
		}
	}
	return false
}
