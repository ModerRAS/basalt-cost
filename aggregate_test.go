package main

import (
	"math"
	"testing"
	"time"
)

func cfgTest() Config {
	loc, _ := time.LoadLocation("Asia/Shanghai")
	return Config{Price: 0.83, MaxGap: 10 * time.Second, TZ: loc}
}

func TestAggregateConstantPowerAndTokens(t *testing.T) {
	cfg := cfgTest()
	cfg.MaxGap = time.Hour
	t0 := time.Date(2026, 12, 28, 10, 0, 0, 0, cfg.TZ)
	samples := []Sample{
		{Ts: t0, PhaseKnown: true, PrefillSlots: 1, Prompt: 100, Reused: 40, Written: 10, PowerW: 300, Started: 1},
		{Ts: t0.Add(3599 * time.Second), PhaseKnown: true, Prompt: 1100, Reused: 240, Written: 210, PowerW: 300, Started: 1},
	}
	h := aggregate(samples, cfg)
	if len(h) != 1 {
		t.Fatalf("hours=%d want 1", len(h))
	}
	if want := 300.0 * 3599 / 3600; h[0].EnergyWh != want {
		t.Errorf("energyWh=%v want %v", h[0].EnergyWh, want)
	}
	if h[0].TotalTokens != 1200 {
		t.Errorf("total=%d want 1200", h[0].TotalTokens)
	}
	if h[0].NewRead != 800 {
		t.Errorf("newRead=%d want 800", h[0].NewRead)
	}
	wantCost := 300.0 * 3599 / 3600 / 1000 * 0.83
	if h[0].CostYuan != wantCost {
		t.Errorf("cost=%v want %v", h[0].CostYuan, wantCost)
	}
	if h[0].CostPer1kTotal == nil || *h[0].CostPer1kTotal != wantCost/1200*1000 {
		t.Errorf("per1k=%v", h[0].CostPer1kTotal)
	}
}

func TestAggregateGapContributesNoEnergy(t *testing.T) {
	cfg := cfgTest()
	t0 := time.Date(2026, 12, 28, 10, 0, 0, 0, cfg.TZ)
	samples := []Sample{
		{Ts: t0, Prompt: 0, PowerW: 300, Started: 1},
		{Ts: t0.Add(60 * time.Second), Prompt: 100, PowerW: 300, Started: 1},
	}
	h := aggregate(samples, cfg)
	if h[0].EnergyWh != 0 || h[0].Gaps != 1 {
		t.Errorf("energy=%v gaps=%d", h[0].EnergyWh, h[0].Gaps)
	}
	if h[0].Prompt != 100 {
		t.Errorf("prompt=%d want 100 (tokens still booked)", h[0].Prompt)
	}
}

func TestAggregateResetDropsTokenDelta(t *testing.T) {
	cfg := cfgTest()
	t0 := time.Date(2026, 12, 28, 10, 0, 0, 0, cfg.TZ)
	samples := []Sample{
		{Ts: t0, Prompt: 500, Written: 50, PowerW: 100, Started: 1},
		{Ts: t0.Add(time.Second), Prompt: 10, Written: 2, PowerW: 100, Started: 2},
	}
	h := aggregate(samples, cfg)
	if h[0].Prompt != 0 || h[0].Resets != 1 {
		t.Errorf("prompt=%d resets=%d", h[0].Prompt, h[0].Resets)
	}
}

func TestAggregatePhaseSplitPrices(t *testing.T) {
	cfg := cfgTest()
	t0 := time.Date(2026, 12, 28, 10, 0, 0, 0, cfg.TZ)
	// 1s prefill: prompt 1000 (900 reused, 100 new-read), 100W.
	// 1s decode: written 50, 200W. 1s idle: 40W.
	samples := []Sample{
		{Ts: t0, PhaseKnown: true, PrefillSlots: 1, PowerW: 100, Started: 1},
		{Ts: t0.Add(time.Second), PhaseKnown: true, DecodeSlots: 1, Prompt: 1000, Reused: 900, PowerW: 200, Started: 1},
		{Ts: t0.Add(2 * time.Second), PhaseKnown: true, Prompt: 1000, Reused: 900, Written: 50, PowerW: 40, Started: 1},
		{Ts: t0.Add(3 * time.Second), PhaseKnown: true, Prompt: 1000, Reused: 900, Written: 50, PowerW: 40, Started: 1},
	}
	h := aggregate(samples, cfg)
	if len(h) != 1 {
		t.Fatalf("hours=%d want 1", len(h))
	}
	t.Logf("hourly: %+v", h[0])
	if h[0].CostPer1kOutput != nil {
		t.Logf("output price=%v", *h[0].CostPer1kOutput)
	}
	if h[0].CostPer1kNewRead != nil {
		t.Logf("newRead price=%v", *h[0].CostPer1kNewRead)
	}
	if want := 150.0 / 3600; h[0].PrefillWh != want { // trapezoid of 100W and 200W
		t.Errorf("prefillWh=%v want %v", h[0].PrefillWh, want)
	}
	if want := 120.0 / 3600; h[0].DecodeWh != want { // trapezoid of 200W and 40W
		t.Errorf("decodeWh=%v want %v", h[0].DecodeWh, want)
	}
	if want := 40.0 / 3600; h[0].IdleWh != want {
		t.Errorf("idleWh=%v want %v", h[0].IdleWh, want)
	}
	if h[0].CacheWh != 0 || math.Abs(h[0].NewReadWh-h[0].PrefillWh) > 1e-12 {
		t.Errorf("cacheWh=%v newReadWh=%v prefill=%v", h[0].CacheWh, h[0].NewReadWh, h[0].PrefillWh)
	}
	if h[0].CostPer1kCache == nil || *h[0].CostPer1kCache != 0 {
		t.Errorf("cache price=%v want 0", h[0].CostPer1kCache)
	}
	wantNew := (150.0 / 3600 / 1000 * 0.83) / 100 * 1000
	if h[0].CostPer1kNewRead == nil || math.Abs(*h[0].CostPer1kNewRead-wantNew) > 1e-12 {
		t.Errorf("newRead price=%v want %v", *h[0].CostPer1kNewRead, wantNew)
	}
	wantOut := (120.0 / 3600 / 1000 * 0.83) / 50 * 1000
	if h[0].CostPer1kOutput == nil || math.Abs(*h[0].CostPer1kOutput-wantOut) > 1e-12 {
		t.Errorf("output price=%v want %v", *h[0].CostPer1kOutput, wantOut)
	}
}
