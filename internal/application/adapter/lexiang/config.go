// Package lexiang implements the real WeKnora -> Lexiang writer over the
// MCP Streamable HTTP transport. It deliberately keeps credentials out of
// configuration files, logs, audit rows and hashes.
package lexiang

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Environment variables. Credentials are process-scoped only: no .env reader
// exists anywhere in this package.
const (
	EnvWriterMode       = "LEXIANG_SYNC_WRITER_MODE"
	EnvToken            = "LEXIANG_MCP_TOKEN"
	EnvCompanyFrom      = "COMPANY_FROM"
	EnvEndpoint         = "LEXIANG_MCP_ENDPOINT"
	EnvConnectTimeout   = "LEXIANG_MCP_CONNECT_TIMEOUT"
	EnvRequestTimeout   = "LEXIANG_MCP_REQUEST_TIMEOUT"
	EnvMaxRetries       = "LEXIANG_MCP_MAX_RETRIES"
	EnvRetryBase        = "LEXIANG_MCP_RETRY_BASE"
	EnvRetryMax         = "LEXIANG_MCP_RETRY_MAX"
	EnvCircuitThreshold = "LEXIANG_MCP_CIRCUIT_THRESHOLD"
	EnvCircuitOpen      = "LEXIANG_MCP_CIRCUIT_OPEN"
	EnvRateRPS          = "LEXIANG_MCP_RATE_RPS"

	ModeFake = "fake"
	ModeReal = "real"

	DefaultEndpoint         = "https://mcp.lexiang-app.com/mcp"
	DefaultConnectTimeout   = 3 * time.Second
	DefaultRequestTimeout   = 15 * time.Second
	DefaultMaxRetries       = 8
	DefaultRetryBase        = 5 * time.Second
	DefaultRetryMax         = 15 * time.Minute
	DefaultCircuitThreshold = 10
	DefaultCircuitOpen      = 30 * time.Second
)

// Config is the fully validated runtime configuration of the real adapter.
// Token and CompanyFrom are only ever populated from os.Getenv.
type Config struct {
	Mode             string
	Endpoint         string
	Token            string
	CompanyFrom      string
	ConnectTimeout   time.Duration
	RequestTimeout   time.Duration
	MaxRetries       int
	RetryBase        time.Duration
	RetryMax         time.Duration
	CircuitThreshold int
	CircuitOpen      time.Duration
	RateRPS          float64

	// Fingerprint is sha256(token)[:8]; it is the only token-derived value
	// allowed in logs. It never contains token material or company_from.
	Fingerprint string
}

// WriterModeFromEnv reports the configured writer mode, defaulting to fake.
// An unknown value is returned verbatim so LoadConfig can fail fast with a
// precise error instead of silently downgrading to fake.
func WriterModeFromEnv() string {
	mode := strings.ToLower(strings.TrimSpace(os.Getenv(EnvWriterMode)))
	if mode == "" {
		return ModeFake
	}
	return mode
}

// LoadConfig reads and validates all adapter settings from the process
// environment. In real mode a missing credential is an error: there is no
// fallback to the recording writer and no attempt to read a .env file.
func LoadConfig() (*Config, error) {
	mode := WriterModeFromEnv()
	cfg := &Config{
		Mode:             mode,
		Endpoint:         envString(EnvEndpoint, DefaultEndpoint),
		Token:            os.Getenv(EnvToken),
		CompanyFrom:      os.Getenv(EnvCompanyFrom),
		ConnectTimeout:   envDuration(EnvConnectTimeout, DefaultConnectTimeout),
		RequestTimeout:   envDuration(EnvRequestTimeout, DefaultRequestTimeout),
		MaxRetries:       envInt(EnvMaxRetries, DefaultMaxRetries),
		RetryBase:        envDuration(EnvRetryBase, DefaultRetryBase),
		RetryMax:         envDuration(EnvRetryMax, DefaultRetryMax),
		CircuitThreshold: envInt(EnvCircuitThreshold, DefaultCircuitThreshold),
		CircuitOpen:      envDuration(EnvCircuitOpen, DefaultCircuitOpen),
		RateRPS:          envFloat(EnvRateRPS, 0),
	}
	if mode != ModeFake && mode != ModeReal {
		return nil, fmt.Errorf("lexiang adapter: invalid %s %q (want %q or %q)", EnvWriterMode, mode, ModeFake, ModeReal)
	}
	if cfg.Endpoint == "" {
		return nil, fmt.Errorf("lexiang adapter: %s must not be empty", EnvEndpoint)
	}
	u, err := url.Parse(cfg.Endpoint)
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, fmt.Errorf("lexiang adapter: %s must be an absolute http(s) URL", EnvEndpoint)
	}
	if cfg.ConnectTimeout <= 0 || cfg.RequestTimeout <= 0 {
		return nil, fmt.Errorf("lexiang adapter: connect/request timeout must be positive")
	}
	if cfg.MaxRetries < 0 || cfg.RetryBase <= 0 || cfg.RetryMax < cfg.RetryBase {
		return nil, fmt.Errorf("lexiang adapter: invalid retry window")
	}
	if cfg.CircuitThreshold <= 0 || cfg.CircuitOpen <= 0 {
		return nil, fmt.Errorf("lexiang adapter: invalid circuit settings")
	}
	if cfg.RateRPS < 0 {
		return nil, fmt.Errorf("lexiang adapter: %s must not be negative", EnvRateRPS)
	}
	if mode == ModeReal {
		if strings.TrimSpace(cfg.Token) == "" {
			return nil, fmt.Errorf("lexiang adapter: %s is required in %s mode", EnvToken, ModeReal)
		}
		if strings.TrimSpace(cfg.CompanyFrom) == "" {
			return nil, fmt.Errorf("lexiang adapter: %s is required in %s mode", EnvCompanyFrom, ModeReal)
		}
		cfg.Fingerprint = Fingerprint(cfg.Token)
	}
	return cfg, nil
}

// Fingerprint returns the only safe token derivative: the first 8 hex digits
// of SHA-256. It cannot be reversed and is safe for structured logs.
func Fingerprint(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])[:8]
}

// SafeSummary renders the effective non-secret settings for startup logs.
// It deliberately omits the endpoint (which carries company_from), the token
// and company_from itself. Operators can use it to confirm that a tuned
// duration actually took effect instead of silently falling back to default.
func (c *Config) SafeSummary() string {
	return fmt.Sprintf("connect_timeout=%s request_timeout=%s max_retries=%d retry_base=%s retry_max=%s circuit_threshold=%d circuit_open=%s rate_rps=%g",
		c.ConnectTimeout, c.RequestTimeout, c.MaxRetries, c.RetryBase, c.RetryMax,
		c.CircuitThreshold, c.CircuitOpen, c.RateRPS)
}

// EndpointURL builds the request URL. company_from is a URL query parameter
// only: it is never stored, hashed or written to a log/audit body.
func (c *Config) EndpointURL() string {
	u, err := url.Parse(c.Endpoint)
	if err != nil {
		return c.Endpoint
	}
	q := u.Query()
	q.Set("company_from", c.CompanyFrom)
	u.RawQuery = q.Encode()
	return u.String()
}

func envString(key, fallback string) string {
	if raw := strings.TrimSpace(os.Getenv(key)); raw != "" {
		return raw
	}
	return fallback
}

func envDuration(key string, fallback time.Duration) time.Duration {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	d, err := time.ParseDuration(raw)
	if err != nil || d <= 0 {
		return fallback
	}
	return d
}

func envInt(key string, fallback int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < 0 {
		return fallback
	}
	return n
}

func envFloat(key string, fallback float64) float64 {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	f, err := strconv.ParseFloat(raw, 64)
	if err != nil || f < 0 {
		return fallback
	}
	return f
}
