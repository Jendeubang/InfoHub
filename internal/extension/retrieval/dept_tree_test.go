package retrieval

import (
	"reflect"
	"testing"
)

// Tree: 1(root) -> 2(总裁办) -> 20(质量组) -> 200(检验班)
func testTree() []DeptNode {
	return []DeptNode{
		{ID: 1, ParentID: 0},
		{ID: 2, ParentID: 1},
		{ID: 3, ParentID: 1}, // 生产部
		{ID: 20, ParentID: 2},
		{ID: 200, ParentID: 20},
	}
}

func TestAncestorsArbitraryDepth(t *testing.T) {
	got := AncestorsOf(200, testTree())
	want := []int64{200, 20, 2, 1}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("ancestors of 200: got %v want %v", got, want)
	}
}

func TestAncestorsCycleSafe(t *testing.T) {
	cyclic := []DeptNode{{ID: 1, ParentID: 2}, {ID: 2, ParentID: 1}}
	got := AncestorsOf(1, cyclic)
	if len(got) > 2 {
		t.Errorf("cycle not stopped: %v", got)
	}
}

func TestDeptAuthorized(t *testing.T) {
	tree := testTree()
	cases := []struct {
		name   string
		user   []int64
		grants []DeptGrant
		want   bool
	}{
		{"direct grant", []int64{3}, []DeptGrant{{DeptID: 3}}, true},
		{"parent include_children direct child", []int64{20}, []DeptGrant{{DeptID: 2, IncludeChildren: true}}, true},
		{"grandparent include_children (T-13 fix)", []int64{200}, []DeptGrant{{DeptID: 2, IncludeChildren: true}}, true},
		{"great-grandparent include_children", []int64{200}, []DeptGrant{{DeptID: 1, IncludeChildren: true}}, true},
		{"parent without include_children does NOT grant", []int64{200}, []DeptGrant{{DeptID: 2}}, false},
		{"unrelated branch denied", []int64{3}, []DeptGrant{{DeptID: 2, IncludeChildren: true}}, false},
		{"multi-dept user one matches", []int64{3, 200}, []DeptGrant{{DeptID: 2, IncludeChildren: true}}, true},
		{"no grants", []int64{200}, nil, false},
		{"self include_children grants self and descendants", []int64{2}, []DeptGrant{{DeptID: 2, IncludeChildren: true}}, true},
	}
	for _, c := range cases {
		if got := DeptAuthorized(c.user, tree, c.grants); got != c.want {
			t.Errorf("%s: got %v want %v", c.name, got, c.want)
		}
	}
}
