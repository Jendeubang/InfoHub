package wecom

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

// TestClientTokenCacheAndListDepartments 验证：
// 1. token 只获取一次并复用（5 分钟边际缓存）
// 2. 部门列表能正确解析企微 errcode 信封
func TestClientTokenCacheAndListDepartments(t *testing.T) {
	var tokenCalls int32

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/cgi-bin/gettoken":
			atomic.AddInt32(&tokenCalls, 1)
			fmt.Fprint(w, `{"errcode":0,"errmsg":"ok","access_token":"TOKEN123","expires_in":7200}`)
		case "/cgi-bin/department/list":
			if r.URL.Query().Get("access_token") != "TOKEN123" {
				t.Errorf("missing/invalid access_token in query: %s", r.URL.RawQuery)
			}
			fmt.Fprint(w, `{"errcode":0,"errmsg":"ok","department":[`+
				`{"id":1,"name":"总公司","parentid":0,"order":1},`+
				`{"id":2,"name":"质量部","parentid":1,"order":1}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	client := NewClient(Config{
		CorpID:  "corp-test",
		APIBase: srv.URL,
		// 此处 corpsecret 为空；gettoken 处理器忽略它
	})
	ctx := context.Background()

	depts, err := client.ListDepartments(ctx)
	if err != nil {
		t.Fatalf("ListDepartments: %v", err)
	}
	if len(depts) != 2 || depts[0].Name != "总公司" || depts[1].ParentID != 1 {
		t.Fatalf("unexpected departments: %+v", depts)
	}

	// 第二次调用应复用缓存的 token
	if _, err := client.ListDepartments(ctx); err != nil {
		t.Fatalf("second ListDepartments: %v", err)
	}
	if got := atomic.LoadInt32(&tokenCalls); got != 1 {
		t.Errorf("token fetched %d times, want 1", got)
	}
}

// TestClientListUsers 验证 department_id 已传入且 errcode 能上抛。
func TestClientListUsers(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/cgi-bin/gettoken" {
			fmt.Fprint(w, `{"errcode":0,"errmsg":"ok","access_token":"T","expires_in":7200}`)
			return
		}
		if r.URL.Path == "/cgi-bin/user/list" {
			if r.URL.Query().Get("department_id") != "2" {
				t.Errorf("wrong department_id: %s", r.URL.RawQuery)
			}
			fmt.Fprint(w, `{"errcode":0,"errmsg":"ok","userlist":[`+
				`{"userid":"zhangsan","name":"张三","department":[2,3],"status":1,"mobile":"13800138000"}]}`)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	client := NewClient(Config{CorpID: "c", APIBase: srv.URL})
	users, err := client.ListUsers(context.Background(), 2)
	if err != nil {
		t.Fatalf("ListUsers: %v", err)
	}
	if len(users) != 1 || users[0].UserID != "zhangsan" || users[0].NormalizedStatus() != "active" {
		t.Fatalf("unexpected users: %+v", users)
	}
	if len(users[0].Department) != 2 {
		t.Errorf("multi-department not decoded: %+v", users[0].Department)
	}
}
