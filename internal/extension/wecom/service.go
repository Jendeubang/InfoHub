package wecom

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/robfig/cron/v3"

	"github.com/Tencent/WeKnora/internal/logger"
	weruntime "github.com/Tencent/WeKnora/internal/runtime"
	secutils "github.com/Tencent/WeKnora/internal/utils"
)

const (
	syncCronSpec   = "0 0 */1 * * *" // hourly — AC-04 requires <=1h deactivation
	envCorpID      = "WECOM_CORP_ID"
	envCorpSecret  = "WECOM_CORP_SECRET"
	envAgentID     = "WECOM_AGENT_ID"
	envSyncEnabled = "WECOM_DIR_SYNC_ENABLED"
)

// SyncService 编排通讯录同步（SPEC-ID-02，T-08）。
type SyncService struct {
	repo *Repository
	mu   sync.Mutex
	cron *cron.Cron
	started bool
}

func NewSyncService(repo *Repository) *SyncService {
	return &SyncService{
		repo: repo,
		cron: cron.New(cron.WithSeconds(), cron.WithChain(
			cron.Recover(cron.DefaultLogger),
			cron.SkipIfStillRunning(cron.DefaultLogger),
		)),
	}
}

// loadConfig 从环境变量读取凭据。secret 可以是明文（开发）或
// enc:v1:...（生产，经 utils.DecryptStoredSecret + SYSTEM_AES_KEY）。
func loadConfig() (Config, error) {
	corpID := strings.TrimSpace(os.Getenv(envCorpID))
	secret := strings.TrimSpace(os.Getenv(envCorpSecret))
	if corpID == "" || secret == "" {
		return Config{}, fmt.Errorf("%s/%s not set", envCorpID, envCorpSecret)
	}
	if strings.HasPrefix(secret, secutils.EncPrefix) {
		plain, err := secutils.DecryptStoredSecret(secret)
		if err != nil {
			return Config{}, fmt.Errorf("decrypt %s: %w", envCorpSecret, err)
		}
		secret = plain
	}
	return Config{
		CorpID:     corpID,
		CorpSecret: secret,
		AgentID:    strings.TrimSpace(os.Getenv(envAgentID)),
	}, nil
}

// SyncEnabled 判断是否需要启动周期同步。
// 默认关闭，避免未配置的实例刷错误日志。
func SyncEnabled() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv(envSyncEnabled)), "true")
}

// SyncOnce 执行一次完整同步；可通过 API 手动调用。
func (s *SyncService) SyncOnce(ctx context.Context) (*SyncStats, error) {
	cfg, err := loadConfig()
	if err != nil {
		return nil, err
	}
	client := NewClient(cfg)
	started := time.Now()
	stats := &SyncStats{SyncedAt: started}

	// 1）部门
	depts, err := client.ListDepartments(ctx)
	if err != nil {
		return nil, fmt.Errorf("list departments: %w", err)
	}
	if err := s.repo.UpsertDepartments(ctx, depts, started); err != nil {
		return nil, fmt.Errorf("persist departments: %w", err)
	}
	stats.Departments = len(depts)

	// 2）成员——遍历所有部门，按 userid 去重（一人多部门）
	seen := map[string]User{}
	for _, d := range depts {
		users, err := client.ListUsers(ctx, d.DeptID)
		if err != nil {
			return nil, fmt.Errorf("list users dept=%d: %w", d.DeptID, err)
		}
		for _, u := range users {
			// 同一用户出现在父子部门或多个部门时合并并去重其部门关系
			if prev, ok := seen[u.UserID]; ok {
				merged := make([]int64, 0, len(prev.Department)+len(u.Department))
				exist := make(map[int64]struct{}, len(prev.Department)+len(u.Department))
				for _, id := range prev.Department {
					if _, dup := exist[id]; !dup {
						exist[id] = struct{}{}
						merged = append(merged, id)
					}
				}
				for _, id := range u.Department {
					if _, dup := exist[id]; !dup {
						exist[id] = struct{}{}
						merged = append(merged, id)
					}
				}
				u.Department = merged
			}
			seen[u.UserID] = u
		}
	}

	userList := make([]User, 0, len(seen))
	ids := make([]string, 0, len(seen))
	for id, u := range seen {
		userList = append(userList, u)
		ids = append(ids, id)
	}
	disabled, err := s.repo.UpsertUsers(ctx, userList, started)
	if err != nil {
		return nil, fmt.Errorf("persist users: %w", err)
	}
	stats.Users = len(userList)
	stats.Disabled = disabled

	// 3）停用本次未出现的成员（离职，AC-04）并联动吊销本地账号与会话令牌。
	stale, err := s.repo.MarkStale(ctx, ids, started)
	if err != nil {
		return nil, fmt.Errorf("mark stale: %w", err)
	}
	stats.Disabled += int(stale)
	if cascaded, cErr := s.repo.CascadeDisableLocalUsers(ctx, started); cErr != nil {
		logger.Warnf(ctx, "[WecomDir] cascade disable local users failed: %v", cErr)
	} else if cascaded > 0 {
		logger.Infof(ctx, "[WecomDir] cascaded deactivation to %d bound local user(s)", cascaded)
	}
	stats.Duration = time.Since(started).String()

	logger.Infof(ctx, "[WecomDir] sync done: depts=%d users=%d disabled=%d in %s",
		stats.Departments, stats.Users, stats.Disabled, stats.Duration)
	return stats, nil
}

// Start 注册每小时定时任务。幂等。
func (s *SyncService) Start(ctx context.Context) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.started {
		return nil
	}
	if !SyncEnabled() {
		logger.Infof(ctx, "[WecomDir] periodic sync disabled (set %s=true to enable)", envSyncEnabled)
		return nil
	}
	if _, err := s.cron.AddFunc(syncCronSpec, func() {
		if _, e := s.SyncOnce(context.Background()); e != nil {
			logger.Warnf(context.Background(), "[WecomDir] scheduled sync failed: %v", e)
		}
	}); err != nil {
		return err
	}
	s.cron.Start()
	s.started = true
	logger.Infof(ctx, "[WecomDir] hourly sync scheduled")
	return nil
}

// Stop 停止调度器并等待进行中的同步（供 ResourceCleaner 调用）。
func (s *SyncService) Stop(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.started {
		return
	}
	// cron.Stop() 返回 context.Context（robfig/cron v3）；等待其 Done()。
	if !weruntime.WaitFor(s.cron.Stop().Done(), 10*time.Second) {
		logger.Warnf(ctx, "[WecomDir] in-flight sync still running after 10s; continuing shutdown")
	}
	s.started = false
}
