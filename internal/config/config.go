// Package config loads server settings from environment variables
// (optionally from a .env file in the working directory).
package config

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"geopulse/internal/crypto"
)

type Config struct {
	Addr          string
	DataDir       string
	DBPath        string
	MasterKey     []byte
	AdminUser     string
	AdminPassword string
	SecureCookies bool
	SessionTTL    time.Duration
	LogFormat     string // "text" or "json"

	APICheckerURL string // internal Python api-checker service
	CheckerToken  string // shared bearer token with the api-checker

	AgentSecret   string // HMAC secret shared with region agents
	LocalAgentURL string // registered automatically at startup (Compose / dev agent)

	DisableAgentPings bool // tests
}

func Load() (*Config, error) {
	_ = LoadDotEnv(".env")

	c := &Config{
		Addr:          env("GEOPULSE_ADDR", ":8080"),
		DataDir:       env("GEOPULSE_DATA_DIR", "data"),
		AdminUser:     env("GEOPULSE_ADMIN_USER", "admin"),
		AdminPassword: os.Getenv("GEOPULSE_ADMIN_PASSWORD"),
		LogFormat:     env("GEOPULSE_LOG_FORMAT", "text"),
		APICheckerURL: env("GEOPULSE_API_CHECKER_URL", "http://127.0.0.1:8090"),
		CheckerToken:  strings.TrimSpace(os.Getenv("GEOPULSE_CHECKER_TOKEN")),
		AgentSecret:   strings.TrimSpace(os.Getenv("GEOPULSE_AGENT_SECRET")),
		LocalAgentURL: strings.TrimSpace(os.Getenv("GEOPULSE_LOCAL_AGENT_URL")),
	}
	c.DBPath = env("GEOPULSE_DB_PATH", filepath.Join(c.DataDir, "geopulse.db"))

	var err error
	if c.SecureCookies, err = boolEnv("GEOPULSE_SECURE_COOKIES", false); err != nil {
		return nil, err
	}
	hours, err := intEnv("GEOPULSE_SESSION_TTL_HOURS", 168)
	if err != nil {
		return nil, err
	}
	if hours < 1 {
		hours = 1
	}
	c.SessionTTL = time.Duration(hours) * time.Hour

	raw := os.Getenv("GEOPULSE_MASTER_KEY")
	if raw == "" {
		return nil, errors.New("GEOPULSE_MASTER_KEY is not set; generate one with `go run ./cmd/server genkey` and put it in .env")
	}
	if c.MasterKey, err = crypto.ParseKey(raw); err != nil {
		return nil, fmt.Errorf("GEOPULSE_MASTER_KEY: %w", err)
	}
	return c, nil
}

// LoadDotEnv reads KEY=VALUE lines from path. Variables already set in the
// environment win. Missing file is not an error.
func LoadDotEnv(path string) error {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(strings.TrimPrefix(sc.Text(), string(rune(0xFEFF)))) // PowerShell 5.1 writes a BOM
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if len(v) >= 2 && (v[0] == '"' && v[len(v)-1] == '"' || v[0] == '\'' && v[len(v)-1] == '\'') {
			v = v[1 : len(v)-1]
		}
		if _, set := os.LookupEnv(k); !set {
			os.Setenv(k, v)
		}
	}
	return sc.Err()
}

func env(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}

func boolEnv(k string, def bool) (bool, error) {
	v := strings.TrimSpace(os.Getenv(k))
	if v == "" {
		return def, nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return false, fmt.Errorf("%s: %w", k, err)
	}
	return b, nil
}

func intEnv(k string, def int) (int, error) {
	v := strings.TrimSpace(os.Getenv(k))
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, fmt.Errorf("%s: %w", k, err)
	}
	return n, nil
}
