package wecom

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Tencent/WeKnora/internal/types"
	"github.com/gin-gonic/gin"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestManualAccountBindingAndUnbind(t *testing.T) {
	gin.SetMode(gin.TestMode)
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	ddls := []string{
		`CREATE TABLE users (id TEXT PRIMARY KEY, username TEXT, email TEXT, is_active BOOLEAN, deleted_at TIMESTAMP NULL)`,
		`CREATE TABLE tenant_members (tenant_id BIGINT, user_id TEXT, role TEXT, created_at TIMESTAMP)`,
		`CREATE TABLE wecom_department (dept_id BIGINT PRIMARY KEY, name TEXT, parent_id BIGINT, sort INT)`,
		`CREATE TABLE wecom_user (id TEXT PRIMARY KEY, userid TEXT, name TEXT, status TEXT, local_user_id TEXT NULL, bound_at TIMESTAMP NULL, deleted_at TIMESTAMP NULL)`,
		`CREATE TABLE user_dept_map (user_id TEXT, dept_id BIGINT)`,
	}
	for _, ddl := range ddls {
		if err := db.Exec(ddl).Error; err != nil {
			t.Fatalf("ddl: %v", err)
		}
	}
	db.Exec(`INSERT INTO users VALUES ('u-share', '测试员工', 'test@demo.com', 1, NULL)`)
	db.Exec(`INSERT INTO tenant_members VALUES (1, 'u-share', 'viewer', CURRENT_TIMESTAMP)`)
	db.Exec(`INSERT INTO wecom_department VALUES (10, '品质部', 1, 1)`)
	db.Exec(`INSERT INTO wecom_user VALUES ('wu-1', 'ligong', '李工', 'active', NULL, NULL, NULL)`)
	db.Exec(`INSERT INTO user_dept_map VALUES ('wu-1', 10)`)

	dh := NewDepartmentsHandler(db)
	r := gin.New()
	r.GET("/account-bindings", func(c *gin.Context) {
		ctx := context.WithValue(context.Background(), types.TenantIDContextKey, uint64(1))
		c.Request = c.Request.WithContext(ctx)
		dh.ListAccountBindings(c)
	})
	r.PUT("/account-bindings", func(c *gin.Context) {
		ctx := context.WithValue(context.Background(), types.TenantIDContextKey, uint64(1))
		c.Request = c.Request.WithContext(ctx)
		dh.SaveAccountBinding(c)
	})

	// 1. 绑定分享链接注册账号 u-share 到企微成员 ligong
	b, _ := json.Marshal(map[string]string{"local_user_id": "u-share", "wecom_userid": "ligong"})
	req := httptest.NewRequest(http.MethodPut, "/account-bindings", bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("bind failed: %d %s", w.Code, w.Body.String())
	}

	// 2. 查询绑定列表确认部门和企微名已带出
	req = httptest.NewRequest(http.MethodGet, "/account-bindings", nil)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("list failed: %d %s", w.Code, w.Body.String())
	}
	var listResp struct {
		Data struct {
			Accounts []AccountBindingRow `json:"accounts"`
		} `json:"data"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &listResp)
	if len(listResp.Data.Accounts) != 1 || listResp.Data.Accounts[0].WecomUserID != "ligong" || len(listResp.Data.Accounts[0].WecomDepts) != 1 {
		t.Fatalf("unexpected bound account row: %+v", listResp.Data.Accounts)
	}

	// 3. 解绑
	b2, _ := json.Marshal(map[string]string{"local_user_id": "u-share", "wecom_userid": ""})
	req = httptest.NewRequest(http.MethodPut, "/account-bindings", bytes.NewReader(b2))
	req.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("unbind failed: %d %s", w.Code, w.Body.String())
	}
}
