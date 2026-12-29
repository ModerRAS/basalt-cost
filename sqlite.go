package main

import (
	"database/sql"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

// SQLite mirror of the CSV reports: hourly and daily aggregates only.
// 1 Hz raw samples are never written to the database (they would bloat it
// and contend for the write lock); samples.jsonl stays the source of truth
// and the database is a queryable, upsert-able copy of the aggregates.
// Writes happen only inside flushReports, after the files are written, in
// a single transaction, and failures are warnings only.

const sqliteSchema = `
CREATE TABLE IF NOT EXISTS hourly (
	hour TEXT PRIMARY KEY,
	requests INTEGER, prompt_tokens INTEGER, reused_tokens INTEGER,
	new_read_tokens INTEGER, output_tokens INTEGER, total_tokens INTEGER,
	energy_wh REAL, energy_kwh REAL, avg_power_w REAL, integrated_s REAL,
	observed_s REAL, coverage REAL, gaps INTEGER, resets INTEGER, samples INTEGER,
	prefill_wh REAL, decode_wh REAL, idle_wh REAL, unattributed_wh REAL,
	cache_wh REAL, new_read_wh REAL,
	cost_yuan REAL, cost_per_1k_total REAL,
	cost_per_1k_cache REAL, cost_per_1k_new_read REAL, cost_per_1k_output REAL,
	local_token_cost_yuan REAL, baseline_yuan REAL, savings_yuan REAL, savings_ratio REAL);
CREATE TABLE IF NOT EXISTS daily (
	date TEXT PRIMARY KEY, hours INTEGER,
	requests INTEGER, prompt_tokens INTEGER, reused_tokens INTEGER,
	new_read_tokens INTEGER, output_tokens INTEGER, total_tokens INTEGER,
	energy_wh REAL, energy_kwh REAL, avg_power_w REAL, integrated_s REAL,
	observed_s REAL, coverage REAL,
	prefill_wh REAL, decode_wh REAL, idle_wh REAL, unattributed_wh REAL,
	cache_wh REAL, new_read_wh REAL, cost_yuan REAL,
	cost_per_1k_total REAL, cost_per_1k_cache REAL,
	cost_per_1k_new_read REAL, cost_per_1k_output REAL,
	local_token_cost_yuan REAL, baseline_yuan REAL, savings_yuan REAL, savings_ratio REAL,
	p99_cost_per_1k_total REAL,
	p99_cost_per_1k_cache REAL, p99_cost_per_1k_new_read REAL,
	p99_cost_per_1k_output REAL);
CREATE TABLE IF NOT EXISTS meta (key TEXT PRIMARY KEY, value TEXT);
`

// nullable turns a *float64 cost into a SQL value (NULL when nil).
func nullable(v *float64) any {
	if v == nil {
		return nil
	}
	return *v
}

// writeAggregatesToSQLite upserts hourly and daily aggregates into cfg.DBPath
// in one transaction and records last_write in the meta table. A no-op when
// DBPath is empty (database disabled).
func writeAggregatesToSQLite(cfg Config, hours []Hourly, daily []Daily) error {
	if cfg.DBPath == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(cfg.DBPath), 0o755); err != nil {
		return err
	}
	db, err := sql.Open("sqlite", cfg.DBPath)
	if err != nil {
		return err
	}
	defer db.Close()
	if _, err := db.Exec(sqliteSchema); err != nil {
		return err
	}
	// Existing databases predate the phase columns: add them if missing.
	for _, tbl := range []string{"hourly", "daily"} {
		for _, col := range []string{"prefill_wh", "decode_wh", "idle_wh", "unattributed_wh", "cache_wh", "new_read_wh", "local_token_cost_yuan", "baseline_yuan", "savings_yuan", "savings_ratio"} {
			_, _ = db.Exec("ALTER TABLE " + tbl + " ADD COLUMN " + col + " REAL")
		}
	}
	tx, err := db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	hStmt, err := tx.Prepare(`INSERT INTO hourly (hour, requests, prompt_tokens, reused_tokens, new_read_tokens, output_tokens, total_tokens, energy_wh, energy_kwh, avg_power_w, integrated_s, observed_s, coverage, gaps, resets, samples, prefill_wh, decode_wh, idle_wh, unattributed_wh, cache_wh, new_read_wh, cost_yuan, cost_per_1k_total, cost_per_1k_cache, cost_per_1k_new_read, cost_per_1k_output, local_token_cost_yuan, baseline_yuan, savings_yuan, savings_ratio) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT(hour) DO UPDATE SET requests=excluded.requests, prompt_tokens=excluded.prompt_tokens, reused_tokens=excluded.reused_tokens, new_read_tokens=excluded.new_read_tokens, output_tokens=excluded.output_tokens, total_tokens=excluded.total_tokens, energy_wh=excluded.energy_wh, energy_kwh=excluded.energy_kwh, avg_power_w=excluded.avg_power_w, integrated_s=excluded.integrated_s, observed_s=excluded.observed_s, coverage=excluded.coverage, gaps=excluded.gaps, resets=excluded.resets, samples=excluded.samples, prefill_wh=excluded.prefill_wh, decode_wh=excluded.decode_wh, idle_wh=excluded.idle_wh, unattributed_wh=excluded.unattributed_wh, cache_wh=excluded.cache_wh, new_read_wh=excluded.new_read_wh, cost_yuan=excluded.cost_yuan, cost_per_1k_total=excluded.cost_per_1k_total, cost_per_1k_cache=excluded.cost_per_1k_cache, cost_per_1k_new_read=excluded.cost_per_1k_new_read, cost_per_1k_output=excluded.cost_per_1k_output, local_token_cost_yuan=excluded.local_token_cost_yuan, baseline_yuan=excluded.baseline_yuan, savings_yuan=excluded.savings_yuan, savings_ratio=excluded.savings_ratio`)
	if err != nil {
		return err
	}
	defer hStmt.Close()
	for _, h := range hours {
		if _, err := hStmt.Exec(h.Hour.Format(time.RFC3339), h.Requests, h.Prompt, h.Reused, h.NewRead, h.Written, h.TotalTokens, h.EnergyWh, h.EnergyKwh, h.AvgPowerW, h.IntegratedS, h.ObservedS, h.Coverage, h.Gaps, h.Resets, h.Samples, h.PrefillWh, h.DecodeWh, h.IdleWh, h.UnattributedWh, h.CacheWh, h.NewReadWh, h.CostYuan, nullable(h.CostPer1kTotal), nullable(h.CostPer1kCache), nullable(h.CostPer1kNewRead), nullable(h.CostPer1kOutput), h.LocalTokenCostYuan, nullable(h.BaselineYuan), nullable(h.SavingsYuan), nullable(h.SavingsRatio)); err != nil {
			return err
		}
	}
	dStmt, err := tx.Prepare(`INSERT INTO daily (date, hours, requests, prompt_tokens, reused_tokens, new_read_tokens, output_tokens, total_tokens, energy_wh, energy_kwh, avg_power_w, integrated_s, observed_s, coverage, prefill_wh, decode_wh, idle_wh, unattributed_wh, cache_wh, new_read_wh, cost_yuan, cost_per_1k_total, cost_per_1k_cache, cost_per_1k_new_read, cost_per_1k_output, local_token_cost_yuan, baseline_yuan, savings_yuan, savings_ratio, p99_cost_per_1k_total, p99_cost_per_1k_cache, p99_cost_per_1k_new_read, p99_cost_per_1k_output) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?) ON CONFLICT(date) DO UPDATE SET hours=excluded.hours, requests=excluded.requests, prompt_tokens=excluded.prompt_tokens, reused_tokens=excluded.reused_tokens, new_read_tokens=excluded.new_read_tokens, output_tokens=excluded.output_tokens, total_tokens=excluded.total_tokens, energy_wh=excluded.energy_wh, energy_kwh=excluded.energy_kwh, avg_power_w=excluded.avg_power_w, integrated_s=excluded.integrated_s, observed_s=excluded.observed_s, coverage=excluded.coverage, prefill_wh=excluded.prefill_wh, decode_wh=excluded.decode_wh, idle_wh=excluded.idle_wh, unattributed_wh=excluded.unattributed_wh, cache_wh=excluded.cache_wh, new_read_wh=excluded.new_read_wh, cost_yuan=excluded.cost_yuan, cost_per_1k_total=excluded.cost_per_1k_total, cost_per_1k_cache=excluded.cost_per_1k_cache, cost_per_1k_new_read=excluded.cost_per_1k_new_read, cost_per_1k_output=excluded.cost_per_1k_output, p99_cost_per_1k_total=excluded.p99_cost_per_1k_total, p99_cost_per_1k_cache=excluded.p99_cost_per_1k_cache, p99_cost_per_1k_new_read=excluded.p99_cost_per_1k_new_read, p99_cost_per_1k_output=excluded.p99_cost_per_1k_output, local_token_cost_yuan=excluded.local_token_cost_yuan, baseline_yuan=excluded.baseline_yuan, savings_yuan=excluded.savings_yuan, savings_ratio=excluded.savings_ratio`)
	if err != nil {
		return err
	}
	defer dStmt.Close()
	for _, d := range daily {
		if _, err := dStmt.Exec(d.Date, d.Hours, d.Requests, d.Prompt, d.Reused, d.NewRead, d.Written, d.TotalTokens, d.EnergyWh, d.EnergyKwh, d.AvgPowerW, d.IntegratedS, d.ObservedS, d.Coverage, d.PrefillWh, d.DecodeWh, d.IdleWh, d.UnattributedWh, d.CacheWh, d.NewReadWh, d.CostYuan, nullable(d.CostPer1kTotal), nullable(d.CostPer1kCache), nullable(d.CostPer1kNewRead), nullable(d.CostPer1kOutput), d.LocalTokenCostYuan, nullable(d.BaselineYuan), nullable(d.SavingsYuan), nullable(d.SavingsRatio), nullable(d.P99Total), nullable(d.P99Cache), nullable(d.P99NewRead), nullable(d.P99Output)); err != nil {
			return err
		}
	}
	now := time.Now()
	if cfg.TZ != nil {
		now = now.In(cfg.TZ)
	}
	if _, err := tx.Exec(`INSERT INTO meta (key, value) VALUES ('last_write', ?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, now.Format(time.RFC3339)); err != nil {
		return err
	}
	return tx.Commit()
}

// dbStatus is the payload of GET /api/db/status.json.
type dbStatus struct {
	Enabled    bool    `json:"enabled"`
	DBPath     string  `json:"db_path"`
	LastWrite  *string `json:"last_write"`
	HourlyRows int     `json:"hourly_rows"`
	DailyRows  int     `json:"daily_rows"`
}

// queryDBStatus reads last_write and row counts from cfg.DBPath. A missing
// file or unreadable database yields zero counts and a nil last_write;
// Enabled is true whenever a path is configured.
func queryDBStatus(cfg Config) dbStatus {
	if cfg.DBPath == "" {
		return dbStatus{Enabled: false}
	}
	st := dbStatus{Enabled: true, DBPath: cfg.DBPath}
	if _, err := os.Stat(cfg.DBPath); err != nil {
		return st
	}
	db, err := sql.Open("sqlite", cfg.DBPath)
	if err != nil {
		return st
	}
	defer db.Close()
	var v sql.NullString
	if err := db.QueryRow(`SELECT value FROM meta WHERE key='last_write'`).Scan(&v); err == nil && v.Valid {
		lw := v.String
		st.LastWrite = &lw
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM hourly`).Scan(&st.HourlyRows); err != nil {
		st.HourlyRows = 0
	}
	if err := db.QueryRow(`SELECT COUNT(*) FROM daily`).Scan(&st.DailyRows); err != nil {
		st.DailyRows = 0
	}
	return st
}
