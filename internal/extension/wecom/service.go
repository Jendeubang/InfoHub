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
	syncCronSpec = "0 0 */1 * * *" // hourly — AC-04 requires <=1h deactivation
	envCorpID    = "WECOM_CORP_ID"
	envCorpSecret = "WECOM_CORP_SECRET"
	envSyncEnabled = "WECOM_DIR_SYNC_ENABLED"
)

// SyncService orchestrates directory sync (SPEC-ID-02, T-08).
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

// loadConfig reads credentials from env. The secret may be plaintext (dev) or
// enc:v1:... (production, via utils.DecryptStoredSecret using SYSTEM_AES_KEY).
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
	return Config{CorpID: corpID, CorpSecret: secret}, nil
}

// SyncEnabled reports whether periodic sync should run.
// Disabled by default so an unconfigured install doesn't spam errors.
func SyncEnabled() bool {
	return strings.EqualFold(strings.TrimSpace(os.Getenv(envSyncEnabled)), "true")
}

// SyncOnce runs one full sync. Safe to call manually via the API endpoint.
func (s *SyncService) SyncOnce(ctx context.Context) (*SyncStats, error) {
	cfg, err := loadConfig()
	if err != nil {
		return nil, err
	}
	client := NewClient(cfg)
	started := time.Now()
	stats := &SyncStats{SyncedAt: started}

	// 1) departments
	depts, err := client.ListDepartments(ctx)
	if err != nil {
		return nil, fmt.Errorf("list departments: %w", err)
	}
	if err := s.repo.UpsertDepartments(ctx, depts, started); err != nil {
		return nil, fmt.Errorf("persist departments: %w", err)
	}
	stats.Departments = len(depts)

	// 2) users — iterate all departments, dedupe by userid (one user, many depts)
	seen := map[string]User{}
	for _, d := range depts {
		users, err := client.ListUsers(ctx, d.DeptID)
		if err != nil {
			return nil, fmt.Errorf("list users dept=%d: %w", d.DeptID, err)
		}
		for _, u := range users {
			// merge dept membership for users appearing in multiple departments
			if prev, ok := seen[u.UserID]; ok {
				u.Department = append(prev.Department, u.Department...)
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

	// 3) deactivate members not seen (departed employees, AC-04)
	stale, err := s.repo.MarkStale(ctx, ids, started)
	if err != nil {
		return nil, fmt.Errorf("mark stale: %w", err)
	}
	stats.Disabled += int(stale)
	stats.Duration = time.Since(started).String()

	logger.Infof(ctx, "[WecomDir] sync done: depts=%d users=%d disabled=%d in %s",
		stats.Departments, stats.Users, stats.Disabled, stats.Duration)
	return stats, nil
}

// Start registers the hourly cron. Idempotent.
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

// Stop halts the scheduler and waits for in-flight syncs (used by ResourceCleaner).
func (s *SyncService) Stop(ctx context.Context) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.started {
		return
	}
	// cron.Stop() returns a context.Context (robfig/cron v3); wait on its Done().
	if !weruntime.WaitFor(s.cron.Stop().Done(), 10*time.Second) {
		logger.Warnf(ctx, "[WecomDir] in-flight sync still running after 10s; continuing shutdown")
	}
	s.started = false
}
