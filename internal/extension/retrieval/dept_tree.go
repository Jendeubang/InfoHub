package retrieval

// 部门树工具函数，用于祖先链授权（SPEC-AU-02，T-13）。
// 纯函数——不依赖数据库，可用任意深度单测。

// DeptNode 是 wecom_department 中所需的最小结构。
type DeptNode struct {
	ID       int64
	ParentID int64
}

// Grant 表示一条 kb_dept_grant 记录。
type DeptGrant struct {
	DeptID          int64
	IncludeChildren bool
}

// AncestorsOf 返回 deptID 及其直到根节点的全部祖先，顺序为
// 自身 → 父 → 祖父……防环（脏数据不会导致死循环）。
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

// DeptAuthorized 实现 SPEC-AU-02：
// - 直接授权给用户的任一部门 → 允许
// - 用户部门的任一祖先带 include_children 授权 → 允许
// - 支持任意深度（祖父、曾祖父……）
// 
// usedDeptIDs 是用户的部门；allNodes 是完整部门树；
// grants 是该知识库的授权记录。
func DeptAuthorized(usedDeptIDs []int64, allNodes []DeptNode, grants []DeptGrant) bool {
	// 构建查找表：部门 ID → 是否被祖先授权覆盖。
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
		// 遍历完整祖先链（继承检查排除自身：
		// "include_children" 指后代，自身的直接授权在上面处理）。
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
