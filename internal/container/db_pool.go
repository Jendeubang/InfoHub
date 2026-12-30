package container

import (
	"context"
	"database/sql"
	"os"
	"strconv"
	"strings"

	"github.com/Tencent/WeKnora/internal/logger"
)

const defaultDBMaxOpenConns = 50

// applyDBMaxOpenConns caps the main database pool at DB_MAX_OPEN_CONNS.
//
// When unset or invalid, defaults to defaultDBMaxOpenConns (50) so a burst of
// parallel requests waits for a free connection instead of exhausting Postgres
// max_connections. Explicitly setting DB_MAX_OPEN_CONNS=0 restores unlimited.
func applyDBMaxOpenConns(ctx context.Context, sqlDB *sql.DB) {
	raw := strings.TrimSpace(os.Getenv("DB_MAX_OPEN_CONNS"))
	if raw == "" {
		sqlDB.SetMaxOpenConns(defaultDBMaxOpenConns)
		logger.Infof(ctx, "Database connection pool capped at default %d open connections", defaultDBMaxOpenConns)
		return
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		sqlDB.SetMaxOpenConns(defaultDBMaxOpenConns)
		logger.Warnf(ctx, "Ignoring invalid DB_MAX_OPEN_CONNS=%q: falling back to default %d", raw, defaultDBMaxOpenConns)
		return
	}
	sqlDB.SetMaxOpenConns(n)
	if n > 0 {
		logger.Infof(ctx, "Database connection pool capped at %d open connections", n)
	}
}
