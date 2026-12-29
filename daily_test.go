package main

import (
	"testing"
	"time"
)

func hourAt(cfg Config, y int, m time.Month, d, hh int) time.Time {
	return time.Date(y, m, d, hh, 0, 0, 0, cfg.TZ)
}

func TestDailyWeightedCostNotArithmeticMean(t *testing.T) {
	cfg := cfgTest()
	h1 := Hourly{Hour: hourAt(cfg, 2026, 12, 28, 10), TotalTokens: 1000, CostYuan: 0.02, PrefillWh: 0.02 / 0.83 * 1000}
	h1.CostPer1kTotal = per1k(h1.CostYuan, h1.TotalTokens)
	h2 := Hourly{Hour: hourAt(cfg, 2026, 12, 28, 11), TotalTokens: 100, CostYuan: 0.02, PrefillWh: 0.02 / 0.83 * 1000}
	h2.CostPer1kTotal = per1k(h2.CostYuan, h2.TotalTokens)
	d := dailyAggregate([]Hourly{h1, h2}, 0.83)
	if len(d) != 1 {
		t.Fatalf("days=%d want 1", len(d))
	}
	if d[0].Hours != 2 || d[0].TotalTokens != 1100 || d[0].CostYuan != 0.04 {
		t.Errorf("hours=%d total=%d cost=%v", d[0].Hours, d[0].TotalTokens, d[0].CostYuan)
	}
	if d[0].CostPer1kTotal == nil {
		t.Fatal("CostPer1kTotal is nil")
	}
	want := 0.04 / 1100 * 1000
	if *d[0].CostPer1kTotal != want {
		t.Errorf("weighted per1k=%v want %v (arithmetic mean would be 0.11)", *d[0].CostPer1kTotal, want)
	}
}

func TestDailyP99NearestRank(t *testing.T) {
	cfg := cfgTest()
	hours := make([]Hourly, 0, 3)
	for i, v := range []float64{1, 2, 3} {
		h := Hourly{Hour: hourAt(cfg, 2026, 12, 28, 10+i), TotalTokens: 1000, CostYuan: v}
		h.CostPer1kTotal = per1k(h.CostYuan, h.TotalTokens)
		hours = append(hours, h)
	}
	d := dailyAggregate(hours, 0.83)
	if len(d) != 1 || d[0].P99Total == nil || *d[0].P99Total != 3 {
		t.Errorf("n=3 p99=%v want 3", d[0].P99Total)
	}
	single := dailyAggregate([]Hourly{hours[0]}, 0.83)
	if len(single) != 1 || single[0].P99Total == nil || *single[0].P99Total != 1 {
		t.Errorf("n=1 p99=%v want 1", single[0].P99Total)
	}
	empty := dailyAggregate([]Hourly{{Hour: hourAt(cfg, 2026, 12, 28, 10), TotalTokens: 10, CostYuan: 0.01}}, 0.83)
	if empty[0].P99Cache != nil || empty[0].CostPer1kCache != nil {
		t.Errorf("empty cache p99=%v weighted=%v, want both nil", empty[0].P99Cache, empty[0].CostPer1kCache)
	}
}

func TestDailyCrossDayGroupingOrderAndSums(t *testing.T) {
	cfg := cfgTest()
	hours := []Hourly{
		{Hour: hourAt(cfg, 2026, 12, 29, 1), Requests: 2, Prompt: 200, Reused: 50, NewRead: 150, Written: 20, TotalTokens: 220, EnergyWh: 2, IntegratedS: 100, ObservedS: 100, CostYuan: 0.002},
		{Hour: hourAt(cfg, 2026, 12, 28, 23), Requests: 1, Prompt: 100, Reused: 10, NewRead: 90, Written: 10, TotalTokens: 110, EnergyWh: 1, IntegratedS: 50, ObservedS: 60, CostYuan: 0.001},
		{Hour: hourAt(cfg, 2026, 12, 28, 22), Requests: 3, Prompt: 300, Reused: 30, NewRead: 270, Written: 30, TotalTokens: 330, EnergyWh: 3, IntegratedS: 70, ObservedS: 70, CostYuan: 0.003},
	}
	d := dailyAggregate(hours, 0.83)
	if len(d) != 2 {
		t.Fatalf("days=%d want 2", len(d))
	}
	if d[0].Date != "2026-12-28" || d[1].Date != "2026-12-29" {
		t.Errorf("order %s, %s want ascending", d[0].Date, d[1].Date)
	}
	if d[0].Hours != 2 || d[0].Requests != 4 || d[0].Prompt != 400 || d[0].TotalTokens != 440 || d[0].EnergyWh != 4 || d[0].IntegratedS != 120 || d[0].ObservedS != 130 || d[0].CostYuan != 0.004 {
		t.Errorf("day1 sums: %+v", d[0])
	}
	if d[0].EnergyKwh != 0.004 || d[0].AvgPowerW != 4*3600/120 || d[0].Coverage != 120.0/130.0 {
		t.Errorf("day1 derived: kwh=%v avg=%v cov=%v", d[0].EnergyKwh, d[0].AvgPowerW, d[0].Coverage)
	}
}
