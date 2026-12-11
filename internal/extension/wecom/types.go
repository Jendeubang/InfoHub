// Package wecom 实现企微通讯录同步（SPEC-ID-02，CL-05）。
// 
// 这是全新的扩展，不修改上游 internal/im/wecom
// （该包处理 bot_id/bot_secret 的智能机器人长连接）。
// 通讯录同步使用不同凭据：corpid + corpsecret（通讯录同步 secret），
// 读取 /cgi-bin/department/list + /cgi-bin/user/list。
// 
// 同步数据落到迁移 000138-000140 创建的表中。
// 按 ADR-006：纯增量，只在 container/router 注册点接线。
package wecom

import "time"

// Config 保存通讯录凭据。corpSecret 以加密形式存储
// （enc:v1:... 经 utils.EncryptAESGCM）——不像 IM 凭据那样明文存 JSONB。
type Config struct {
	CorpID     string `json:"corp_id"`
	CorpSecret string `json:"corp_secret"` // encrypted at rest; decrypted at use
	AgentID    string `json:"agent_id,omitempty"`
	APIBase    string `json:"api_base,omitempty"`
}

// EffectiveAPIBase 返回配置的端点或企微默认值。
// qyapi.weixin.qq.com:443 在出站白名单内（SPEC-IF-03）。
func (c Config) EffectiveAPIBase() string {
	if c.APIBase != "" {
		return c.APIBase
	}
	return "https://qyapi.weixin.qq.com"
}

// Department 对应 wecom_department 的一行（迁移 000138）。
type Department struct {
	DeptID   int64  `json:"id"`
	Name     string `json:"name"`
	ParentID int64  `json:"parentid"`
	Order    int64  `json:"order"`
}

// User 对应 wecom_user 的一行及其部门关系（000139/000140）。
// 企微 /user/list 的 department 字段是整数数组。
type User struct {
	UserID     string  `json:"userid"`
	Name       string  `json:"name"`
	Department []int64 `json:"department"`
	Status     int     `json:"status"` // 1=active, 0=disabled (AC-04)
	Mobile     string  `json:"mobile"` // hashed before storage (ERR-20)
}

// NormalizedStatus 把企微 status 整数映射为存储字符串。
// AC-04：离职用户在下次同步后 1 小时内失去访问权。
func (u User) NormalizedStatus() string {
	if u.Status == 1 {
		return "active"
	}
	return "disabled"
}

// SyncStats 由 SyncOnce 返回，用于可观测性（NF-04）。
type SyncStats struct {
	Departments int       `json:"departments"`
	Users       int       `json:"users"`
	Disabled    int       `json:"disabled"`
	Duration    string    `json:"duration"`
	SyncedAt    time.Time `json:"synced_at"`
}
