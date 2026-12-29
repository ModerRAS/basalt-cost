package main

import (
	"database/sql"
	"path/filepath"
	"testing"
)

func TestSQLiteUpsertSameHourAndReadBack(t *testing.T) {
	cfg := cfgTest()
	cfg.DBPath = filepath.Join(t.TempDir(), "basalt-cost.db")
	h := Hourly{Hour: hourAt(cfg, 2026, 12, 28, 10), Requests: 35, Prompt: 1000, Reused: 900, NewRead: 100, Written: 50, TotalTokens: 1050, EnergyWh: 21.8253, EnergyKwh: 0.0218253, IntegratedS: 303.9, ObservedS: 303.9, CostYuan: 0.018115, Samples: 398}
	h.CostPer1kTotal = per1k(h.CostYuan, h.TotalTokens)
	if err := writeAggregatesToSQLite(cfg, []Hourly{h}, dailyAggregate([]Hourly{h}, 0.83)); err != nil {
		t.Fatalf("first write: %v", err)
	}
	h.CostYuan = 0.02
	h.CostPer1kTotal = per1k(h.CostYuan, h.TotalTokens)
	if err := writeAggregatesToSQLite(cfg, []Hourly{h}, dailyAggregate([]Hourly{h}, 0.83)); err != nil {
		t.Fatalf("second write: %v", err)
	}
	h2 := Hourly{Hour: hourAt(cfg, 2026, 12, 29, 10), TotalTokens: 10, CostYuan: 0.001}
	h2.CostPer1kTotal = per1k(h2.CostYuan, h2.TotalTokens)
	if err := writeAggregatesToSQLite(cfg, []Hourly{h2}, dailyAggregate([]Hourly{h2}, 0.83)); err != nil {
		t.Fatalf("second day write: %v", err)
	}
	st := queryDBStatus(cfg)
	if !st.Enabled || st.HourlyRows != 2 || st.DailyRows != 2 || st.LastWrite == nil {
		t.Errorf("status=%+v want enabled, 2 hourly, 2 daily, last_write set", st)
	}
	if st.DBPath != cfg.DBPath {
		t.Errorf("status db_path=%q want %q", st.DBPath, cfg.DBPath)
	}
	db, err := sql.Open("sqlite", cfg.DBPath)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer db.Close()
	key := h.Hour.Format("2006-01-02T15:04:05-07:00")
	var got sql.NullFloat64
	if err := db.QueryRow(`SELECT cost_per_1k_total FROM hourly WHERE hour = ?`, key).Scan(&got); err != nil {
		t.Fatalf("read back: %v", err)
	}
	if !got.Valid || got.Float64 != *h.CostPer1kTotal {
		t.Errorf("read back cost_per_1k_total=%v want %v", got, *h.CostPer1kTotal)
	}
	var cache sql.NullFloat64
	if err := db.QueryRow(`SELECT cost_per_1k_cache FROM hourly WHERE hour = ?`, key).Scan(&cache); err != nil {
		t.Fatalf("read cache: %v", err)
	}
	if cache.Valid {
		t.Errorf("cache cost_per_1k expected NULL, got %v", cache.Float64)
	}
}

func TestSQLiteDisabledWhenDBPathEmpty(t *testing.T) {
	st := queryDBStatus(Config{})
	if st.Enabled || st.LastWrite != nil || st.HourlyRows != 0 || st.DailyRows != 0 {
		t.Errorf("disabled status=%+v", st)
	}
}
