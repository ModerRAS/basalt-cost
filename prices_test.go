package main

import (
	"math"
	"testing"
	"time"
)

func TestBaselineYuanChargesEachTokenOnce(t *testing.T) {
	p := ModelPrices{InputPerM: 2, CacheReadPerM: 0.2, CacheWritePerM: 1, OutputPerM: 8}
	// new-read pays input + cache-write; cached pays cache-read only; output pays output.
	got := baselineYuan(p, 100, 900, 50)
	want := (100*(2+1) + 900*0.2 + 50*8) / 1e6
	if got != want {
		t.Errorf("baseline=%v want %v", got, want)
	}
	if (ModelPrices{}).configured() {
		t.Errorf("zero prices must be unconfigured")
	}
	if err := (ModelPrices{InputPerM: -1}).validate(); err == nil {
		t.Errorf("negative price must fail validation")
	}
}

func TestAggregateBaselineAndSavings(t *testing.T) {
	cfg := cfgTest()
	cfg.ModelPrices = ModelPrices{InputPerM: 2, CacheReadPerM: 0.2, CacheWritePerM: 1, OutputPerM: 8}
	t0 := time.Date(2026, 12, 28, 10, 0, 0, 0, cfg.TZ)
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
	wantLocal := (150.0/3600 + 120.0/3600) / 1000 * 0.83
	if math.Abs(h[0].LocalTokenCostYuan-wantLocal) > 1e-12 {
		t.Errorf("localTokenCost=%v want %v", h[0].LocalTokenCostYuan, wantLocal)
	}
	wantBase := (100*(2+1) + 900*0.2 + 50*8) / 1e6
	if h[0].BaselineYuan == nil || *h[0].BaselineYuan != wantBase {
		t.Errorf("baseline=%v want %v", h[0].BaselineYuan, wantBase)
	}
	if h[0].SavingsYuan == nil || math.Abs(*h[0].SavingsYuan-(wantBase-wantLocal)) > 1e-12 {
		t.Errorf("savings=%v want %v", h[0].SavingsYuan, wantBase-wantLocal)
	}
	if h[0].SavingsRatio == nil || math.Abs(*h[0].SavingsRatio-(1-wantLocal/wantBase)) > 1e-12 {
		t.Errorf("savingsRatio=%v want %v", h[0].SavingsRatio, 1-wantLocal/wantBase)
	}
}

func TestAggregateSavingsNilWhenPricesUnconfigured(t *testing.T) {
	cfg := cfgTest()
	t0 := time.Date(2026, 12, 28, 10, 0, 0, 0, cfg.TZ)
	samples := []Sample{
		{Ts: t0, PhaseKnown: true, PrefillSlots: 1, PowerW: 100, Started: 1},
		{Ts: t0.Add(time.Second), PhaseKnown: true, Prompt: 1000, Reused: 900, PowerW: 200, Started: 1},
	}
	h := aggregate(samples, cfg)
	if h[0].BaselineYuan != nil || h[0].SavingsYuan != nil || h[0].SavingsRatio != nil {
		t.Errorf("savings fields must be nil without configured prices")
	}
	if h[0].LocalTokenCostYuan <= 0 {
		t.Errorf("localTokenCost=%v want > 0", h[0].LocalTokenCostYuan)
	}
}
