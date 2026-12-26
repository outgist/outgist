// Package config loads outgist settings from <home>/config.toml.
package config

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/BurntSushi/toml"
)

// Budget limits from the design document.
const (
	MinBudget = 300
	MaxBudget = 8000
)

// LLM configures the optional (default off) OpenAI-compatible polish step.
type LLM struct {
	Enabled    bool   `toml:"enabled"`
	BaseURL    string `toml:"base_url"`
	Model      string `toml:"model"`
	APIKeyEnv  string `toml:"api_key_env"`
	TimeoutSec int    `toml:"timeout_sec"`
}

// Config is the on-disk configuration.
type Config struct {
	BudgetTokens      int `toml:"budget_tokens"`
	IndexMaxLines     int `toml:"index_max_lines"`
	RetentionDays     int `toml:"retention_days"`
	MaxStoreMB        int `toml:"max_store_mb"`
	DefaultTimeoutSec int `toml:"default_timeout_sec"`
	LLM               LLM `toml:"llm"`
}

// Default returns the default configuration.
func Default() Config {
	return Config{
		BudgetTokens:      1500,
		IndexMaxLines:     200000,
		RetentionDays:     14,
		MaxStoreMB:        500,
		DefaultTimeoutSec: 0,
		LLM: LLM{
			Enabled:    false,
			BaseURL:    "https://api.openai.com/v1",
			Model:      "gpt-4o-mini",
			APIKeyEnv:  "OUTGIST_LLM_API_KEY",
			TimeoutSec: 30,
		},
	}
}

// ClampBudget constrains a token budget to the supported range.
func ClampBudget(b int) int {
	if b < MinBudget {
		return MinBudget
	}
	if b > MaxBudget {
		return MaxBudget
	}
	return b
}

// HomeDir resolves the outgist data directory. Priority: explicit override, the
// OUTGIST_HOME environment variable, then the per-OS user data location.
func HomeDir(override string) string {
	if override != "" {
		if abs, err := filepath.Abs(override); err == nil {
			return abs
		}
		return override
	}
	if env := os.Getenv("OUTGIST_HOME"); env != "" {
		if abs, err := filepath.Abs(env); err == nil {
			return abs
		}
		return env
	}
	switch runtime.GOOS {
	case "windows":
		if la := os.Getenv("LOCALAPPDATA"); la != "" {
			return filepath.Join(la, "outgist")
		}
	case "darwin":
		if h, err := os.UserHomeDir(); err == nil {
			return filepath.Join(h, "Library", "Application Support", "outgist")
		}
	default:
		if xd := os.Getenv("XDG_DATA_HOME"); xd != "" {
			return filepath.Join(xd, "outgist")
		}
		if h, err := os.UserHomeDir(); err == nil {
			return filepath.Join(h, ".local", "share", "outgist")
		}
	}
	if h, err := os.UserHomeDir(); err == nil {
		return filepath.Join(h, ".outgist")
	}
	return ".outgist"
}

// Path returns the config file path inside home.
func Path(home string) string {
	return filepath.Join(home, "config.toml")
}

// Load reads <home>/config.toml if it exists and applies defaults for missing
// keys. The returned path is the config file that was consulted; found is
// false when the file does not exist (defaults are returned).
func Load(home string) (cfg Config, path string, found bool, err error) {
	cfg = Default()
	path = Path(home)
	data, rerr := os.ReadFile(path)
	if rerr != nil {
		if os.IsNotExist(rerr) {
			return cfg, path, false, nil
		}
		return cfg, path, false, rerr
	}
	if _, derr := toml.Decode(string(data), &cfg); derr != nil {
		return Default(), path, true, fmt.Errorf("parse %s: %w", path, derr)
	}
	normalise(&cfg)
	return cfg, path, true, nil
}

func normalise(c *Config) {
	c.BudgetTokens = ClampBudget(c.BudgetTokens)
	if c.IndexMaxLines <= 0 {
		c.IndexMaxLines = 200000
	}
	if c.RetentionDays <= 0 {
		c.RetentionDays = 14
	}
	if c.MaxStoreMB <= 0 {
		c.MaxStoreMB = 500
	}
	if c.LLM.BaseURL == "" {
		c.LLM.BaseURL = "https://api.openai.com/v1"
	}
	if c.LLM.APIKeyEnv == "" {
		c.LLM.APIKeyEnv = "OUTGIST_LLM_API_KEY"
	}
	if c.LLM.TimeoutSec <= 0 {
		c.LLM.TimeoutSec = 30
	}
}

// Sample returns a commented default config file for documentation.
func Sample() string {
	return strings.Join([]string{
		"# outgist configuration (all keys optional)",
		"budget_tokens = 1500        # digest token budget, 300..8000",
		"index_max_lines = 200000    # max lines indexed in FTS5 per run",
		"retention_days = 14        # runs older than this are removed by gc",
		"max_store_mb = 500         # total stored blob size cap",
		"default_timeout_sec = 0    # 0 = no timeout unless --timeout is passed",
		"",
		"[llm]                      # optional polish, disabled by default and never used implicitly",
		"enabled = false",
		"base_url = \"https://api.openai.com/v1\"",
		"model = \"gpt-4o-mini\"",
		"api_key_env = \"OUTGIST_LLM_API_KEY\"",
		"timeout_sec = 30",
		"",
	}, "\n")
}
