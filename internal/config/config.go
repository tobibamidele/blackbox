// Package config loads runtime configuration from environment variables.
// A .env file is read first if present (without overriding real environment variables).
package config

import (
	"bufio"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/tobibamidele/blackbox/internal/llm"
)

// Config is the full runtime configuration shared by the api, worker and probe binaries.
type Config struct {
	DatabaseURL string

	CGBaseURL    string
	CGAPIKey     string
	CGAuthHeader string
	CGRatePerMin int

	Network string

	HTTPAddr   string
	CORSOrigin string
	// WebDir is a directory holding a built web app (index.html + assets). The API serves it at /
	// when it exists; empty or missing means API-only. Docker sets WEB_DIR=/app/web.
	WebDir string

	WatchInterval      time.Duration
	TokenSnapshotEvery time.Duration

	// LLM configures the investigation agent. If not Enabled(), investigations stop at findings and the bundle.
	LLM llm.Config
}

// Load reads configuration. DATABASE_URL is required; CG_API_KEY is required by callers that talk to CoinGecko.
func Load() (Config, error) {
	loadDotEnv(".env")
	// Platforms such as Brimble assign PORT and route to it, so it takes precedence over HTTP_ADDR.
	addr := getenv("HTTP_ADDR", ":8080")
	if p := os.Getenv("PORT"); p != "" {
		addr = ":" + strings.TrimPrefix(p, ":")
	}
	c := Config{
		DatabaseURL:        os.Getenv("DATABASE_URL"),
		CGBaseURL:          getenv("CG_BASE_URL", "https://pro-api.coingecko.com/api/v3"),
		CGAPIKey:           os.Getenv("CG_API_KEY"),
		CGAuthHeader:       getenv("CG_AUTH_HEADER", "x-cg-pro-api-key"),
		Network:            getenv("NETWORK", "solana"),
		HTTPAddr:           addr,
		CORSOrigin:         getenv("CORS_ORIGIN", "*"),
		WebDir:             getenv("WEB_DIR", "web/dist"),
		WatchInterval:      getdur("WATCH_INTERVAL", 60*time.Second),
		TokenSnapshotEvery: getdur("TOKEN_SNAPSHOT_EVERY", time.Hour),
		LLM:                llm.ConfigFromEnv(os.Getenv),
	}
	n, err := strconv.Atoi(getenv("CG_RATE_PER_MIN", "450"))
	if err != nil || n <= 0 {
		return c, fmt.Errorf("config: CG_RATE_PER_MIN must be a positive integer")
	}
	c.CGRatePerMin = n
	if c.DatabaseURL == "" {
		return c, fmt.Errorf("config: DATABASE_URL is required")
	}
	return c, nil
}

func getenv(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}

func getdur(k string, def time.Duration) time.Duration {
	if v := os.Getenv(k); v != "" {
		if d, err := time.ParseDuration(v); err == nil {
			return d
		}
	}
	return def
}

// loadDotEnv sets variables from a KEY=VALUE file, skipping comments and anything already set.
func loadDotEnv(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.Trim(strings.TrimSpace(v), `"'`)
		if _, set := os.LookupEnv(k); !set {
			os.Setenv(k, v)
		}
	}
}
