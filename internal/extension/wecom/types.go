// Package wecom implements WeCom Contacts directory sync (SPEC-ID-02, CL-05).
//
// This is a NEW extension. It does NOT modify upstream internal/im/wecom
// (which handles intelligent-bot long connections with bot_id/bot_secret).
// Contacts sync uses different credentials: corpid + corpsecret (address-book
// sync secret), and reads /cgi-bin/department/list + /cgi-bin/user/list.
//
// Directory data lands in the tables created by migrations 000138-000140.
// Per ADR-006: additive-only, registered at container/router wiring points.
package wecom

import "time"

// Config holds the address-book credentials. corpSecret is stored ENCRYPTED
// (enc:v1:... via utils.EncryptAESGCM) — never in plaintext JSONB like IM creds.
type Config struct {
	CorpID     string `json:"corp_id"`
	CorpSecret string `json:"corp_secret"` // encrypted at rest; decrypted at use
	APIBase    string `json:"api_base,omitempty"`
}

// EffectiveAPIBase returns the configured endpoint or the WeCom default.
// qyapi.weixin.qq.com:443 is in the egress allowlist (SPEC-IF-03).
func (c Config) EffectiveAPIBase() string {
	if c.APIBase != "" {
		return c.APIBase
	}
	return "https://qyapi.weixin.qq.com"
}

// Department mirrors one row of wecom_department (migration 000138).
type Department struct {
	DeptID   int64  `json:"id"`
	Name     string `json:"name"`
	ParentID int64  `json:"parentid"`
	Order    int64  `json:"order"`
}

// User mirrors one row of wecom_user + its dept membership (000139/000140).
// WeCom /user/list returns department as an int array.
type User struct {
	UserID     string  `json:"userid"`
	Name       string  `json:"name"`
	Department []int64 `json:"department"`
	Status     int     `json:"status"` // 1=active, 0=disabled (AC-04)
	Mobile     string  `json:"mobile"` // hashed before storage (ERR-20)
}

// NormalizedStatus maps WeCom status int to our storage string.
// AC-04: disabled users lose access within 1 hour of the next sync.
func (u User) NormalizedStatus() string {
	if u.Status == 1 {
		return "active"
	}
	return "disabled"
}

// SyncStats is returned by SyncOnce for observability (NF-04).
type SyncStats struct {
	Departments int       `json:"departments"`
	Users       int       `json:"users"`
	Disabled    int       `json:"disabled"`
	Duration    string    `json:"duration"`
	SyncedAt    time.Time `json:"synced_at"`
}
