package main

import (
	"encoding/json"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

// Settings is the persistent, user-editable configuration stored in
// <out>/settings.json. It is read at startup; explicitly passed CLI
// flags override it. The web settings page edits this file.
type Settings struct {
	URL              string  `json:"url"`
	Key              string  `json:"key,omitempty"`
	Price            float64 `json:"price"`
	CacheWeight      float64 `json:"cache_weight"`
	Serve            string  `json:"serve"`
	ExtraPowerW      float64 `json:"extra_power_w"`
	MaxGapSeconds    int     `json:"max_gap_seconds"`
	FlushEverySecond int     `json:"flush_every_seconds"`
	TZ               string  `json:"tz"`
}

// settingsPath is <out>/settings.json.
func settingsPath(outDir string) string {
	return filepath.Join(outDir, "settings.json")
}

// loadSettings reads settings.json. A missing file is not an error:
// the caller keeps the CLI defaults.
func loadSettings(path string) (Settings, bool, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return Settings{}, false, nil
		}
		return Settings{}, false, err
	}
	var s Settings
	if err := json.Unmarshal(data, &s); err != nil {
		return Settings{}, false, fmt.Errorf("settings %s: %w", path, err)
	}
	return s, true, nil
}

func saveSettings(path string, s Settings) error {
	if err := s.validate(); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, append(data, '\n'), 0o644)
}

func (s Settings) validate() error {
	u, err := url.Parse(s.URL)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("invalid url %q (want http(s)://host:port)", s.URL)
	}
	if s.Price < 0 {
		return fmt.Errorf("price must be >= 0")
	}
	if s.CacheWeight < 0 {
		return fmt.Errorf("cache_weight must be >= 0")
	}
	if s.ExtraPowerW < 0 {
		return fmt.Errorf("extra_power_w must be >= 0")
	}
	if s.MaxGapSeconds <= 0 {
		return fmt.Errorf("max_gap_seconds must be > 0")
	}
	if s.FlushEverySecond <= 0 {
		return fmt.Errorf("flush_every_seconds must be > 0")
	}
	host, port, err := net.SplitHostPort(s.Serve)
	if err != nil || host == "" {
		return fmt.Errorf("invalid serve %q (want host:port)", s.Serve)
	}
	p, err := strconv.Atoi(port)
	if err != nil || p < 1 || p > 65535 {
		return fmt.Errorf("invalid serve port %q", port)
	}
	if _, err := time.LoadLocation(s.TZ); err != nil {
		return fmt.Errorf("invalid tz %q: %v", s.TZ, err)
	}
	return nil
}

// applySettings fills cfg from s for every flag the user did not pass
// explicitly (explicit contains flag names from flag.Visit).
func applySettings(cfg *Config, s Settings, explicit map[string]bool) {
	if !explicit["url"] {
		cfg.URL = s.URL
	}
	if !explicit["key"] {
		cfg.Key = s.Key
	}
	if !explicit["price"] {
		cfg.Price = s.Price
	}
	if !explicit["cache-weight"] {
		cfg.CacheWeight = s.CacheWeight
	}
	if !explicit["serve"] {
		cfg.Serve = s.Serve
	}
	if !explicit["extra-power-w"] {
		cfg.ExtraPowerW = s.ExtraPowerW
	}
	if !explicit["max-gap"] {
		cfg.MaxGap = time.Duration(s.MaxGapSeconds) * time.Second
	}
	if !explicit["flush-every"] {
		cfg.FlushEvery = time.Duration(s.FlushEverySecond) * time.Second
	}
	if !explicit["tz"] {
		cfg.TZName = s.TZ
	}
}

// runningSettings reports the effective runtime configuration.
func runningSettings(cfg Config) Settings {
	return Settings{
		URL:              cfg.URL,
		Key:              cfg.Key,
		Price:            cfg.Price,
		CacheWeight:      cfg.CacheWeight,
		Serve:            cfg.Serve,
		ExtraPowerW:      cfg.ExtraPowerW,
		MaxGapSeconds:    int(cfg.MaxGap / time.Second),
		FlushEverySecond: int(cfg.FlushEvery / time.Second),
		TZ:               cfg.TZName,
	}
}
