package main

import (
	"bytes"
	"encoding/csv"
	"math"
	"sort"
	"strconv"
)

// Daily is one calendar-day rollup of hourly buckets. CostPer1k* fields are
// the day's total cost divided by the day's tokens of that class (weighted,
// not an average of hourly rates); P99* fields are the nearest-rank 99th
// percentile of the non-omitted hourly rates of that class. A nil field
// means the class had no tokens that day (cost) or no hourly values (p99).
type Daily struct {
	Date               string   `json:"date"`
	Hours              int      `json:"hours"`
	Requests           int64    `json:"requests"`
	Prompt             int64    `json:"prompt_tokens"`
	Reused             int64    `json:"reused_tokens"`
	NewRead            int64    `json:"new_read_tokens"`
	Written            int64    `json:"output_tokens"`
	TotalTokens        int64    `json:"total_tokens"`
	EnergyWh           float64  `json:"energy_wh"`
	EnergyKwh          float64  `json:"energy_kwh"`
	AvgPowerW          float64  `json:"avg_power_w"`
	IntegratedS        float64  `json:"integrated_s"`
	ObservedS          float64  `json:"observed_s"`
	Coverage           float64  `json:"coverage"`
	PrefillWh          float64  `json:"prefill_wh"`
	DecodeWh           float64  `json:"decode_wh"`
	IdleWh             float64  `json:"idle_wh"`
	UnattributedWh     float64  `json:"unattributed_wh"`
	CacheWh            float64  `json:"cache_wh"`
	NewReadWh          float64  `json:"new_read_wh"`
	CostYuan           float64  `json:"cost_yuan"`
	CostPer1kTotal     *float64 `json:"cost_per_1k_total,omitempty"`
	CostPer1kCache     *float64 `json:"cost_per_1k_cache,omitempty"`
	CostPer1kNewRead   *float64 `json:"cost_per_1k_new_read,omitempty"`
	CostPer1kOutput    *float64 `json:"cost_per_1k_output,omitempty"`
	P99Total           *float64 `json:"p99_cost_per_1k_total,omitempty"`
	P99Cache           *float64 `json:"p99_cost_per_1k_cache,omitempty"`
	P99NewRead         *float64 `json:"p99_cost_per_1k_new_read,omitempty"`
	P99Output          *float64 `json:"p99_cost_per_1k_output,omitempty"`
	LocalTokenCostYuan float64  `json:"local_token_cost_yuan"`
	BaselineYuan       *float64 `json:"baseline_yuan,omitempty"`
	SavingsYuan        *float64 `json:"savings_yuan,omitempty"`
	SavingsRatio       *float64 `json:"savings_ratio,omitempty"`
}

// p99NearestRank returns the nearest-rank 99th percentile of values, or nil
// when there are none: sort ascending and take index ceil(0.99*n)-1.
func p99NearestRank(values []float64) *float64 {
	if len(values) == 0 {
		return nil
	}
	sorted := append([]float64(nil), values...)
	sort.Float64s(sorted)
	idx := int(math.Ceil(0.99*float64(len(sorted)))) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	v := sorted[idx]
	return &v
}

// collectP99 gathers the non-nil hourly rates for one cost class.
func collectP99(hours []Hourly, pick func(Hourly) *float64) []float64 {
	var vals []float64
	for _, h := range hours {
		if v := pick(h); v != nil {
			vals = append(vals, *v)
		}
	}
	return vals
}

// dailyAggregate groups hourly buckets by calendar date (the date of
// Hourly.Hour, already in the configured timezone) in ascending date order.
func dailyAggregate(hours []Hourly, price float64) []Daily {
	type group struct {
		d *Daily
		h []Hourly
	}
	groups := map[string]*group{}
	order := []string{}
	for _, h := range hours {
		date := h.Hour.Format("2006-01-02")
		g, ok := groups[date]
		if !ok {
			g = &group{d: &Daily{Date: date}}
			groups[date] = g
			order = append(order, date)
		}
		g.h = append(g.h, h)
		d := g.d
		d.Hours++
		d.Requests += h.Requests
		d.Prompt += h.Prompt
		d.Reused += h.Reused
		d.NewRead += h.NewRead
		d.Written += h.Written
		d.TotalTokens += h.TotalTokens
		d.EnergyWh += h.EnergyWh
		d.IntegratedS += h.IntegratedS
		d.ObservedS += h.ObservedS
		d.PrefillWh += h.PrefillWh
		d.DecodeWh += h.DecodeWh
		d.IdleWh += h.IdleWh
		d.UnattributedWh += h.UnattributedWh
		d.CacheWh += h.CacheWh
		d.NewReadWh += h.NewReadWh
		d.CostYuan += h.CostYuan
		d.LocalTokenCostYuan += h.LocalTokenCostYuan
		if h.BaselineYuan != nil {
			if d.BaselineYuan == nil {
				v := 0.0
				d.BaselineYuan = &v
			}
			*d.BaselineYuan += *h.BaselineYuan
		}
	}
	sort.Strings(order)
	out := make([]Daily, 0, len(order))
	for _, date := range order {
		g := groups[date]
		d := g.d
		d.EnergyKwh = d.EnergyWh / 1000
		if d.IntegratedS > 0 {
			d.AvgPowerW = d.EnergyWh * 3600 / d.IntegratedS
		}
		if d.ObservedS > 0 {
			d.Coverage = d.IntegratedS / d.ObservedS
		}
		// Weighted per-1k by phase energy: whole-day phase energy over
		// whole-day tokens of the class (same rule as hourly).
		if d.PrefillWh > 0 {
			d.CostPer1kCache = per1k(d.CacheWh/1000*price, d.Reused)
			d.CostPer1kNewRead = per1k(d.NewReadWh/1000*price, d.NewRead)
		}
		if d.DecodeWh > 0 {
			d.CostPer1kOutput = per1k(d.DecodeWh/1000*price, d.Written)
		}
		if d.PrefillWh+d.DecodeWh > 0 {
			d.CostPer1kTotal = per1k((d.PrefillWh+d.DecodeWh)/1000*price, d.TotalTokens)
		}
		d.P99Total = p99NearestRank(collectP99(g.h, func(h Hourly) *float64 { return h.CostPer1kTotal }))
		d.P99Cache = p99NearestRank(collectP99(g.h, func(h Hourly) *float64 { return h.CostPer1kCache }))
		d.P99NewRead = p99NearestRank(collectP99(g.h, func(h Hourly) *float64 { return h.CostPer1kNewRead }))
		d.P99Output = p99NearestRank(collectP99(g.h, func(h Hourly) *float64 { return h.CostPer1kOutput }))
		if d.BaselineYuan != nil && *d.BaselineYuan > 0 {
			sv := *d.BaselineYuan - d.LocalTokenCostYuan
			d.SavingsYuan = &sv
			r := 1 - d.LocalTokenCostYuan / *d.BaselineYuan
			d.SavingsRatio = &r
		}
		out = append(out, *d)
	}
	return out
}

// writeDaily writes daily.csv, one row per calendar day. Atomic, like
// writeCSV. Nil cost/p99 fields become empty cells.
func writeDaily(path string, hours []Hourly, price float64) error {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	_ = w.Write([]string{"date", "hours", "requests", "prompt_tokens", "reused_tokens", "new_read_tokens", "output_tokens", "total_tokens", "energy_wh", "energy_kwh", "avg_power_w", "integrated_s", "observed_s", "coverage", "prefill_wh", "decode_wh", "idle_wh", "unattributed_wh", "cache_wh", "new_read_wh", "cost_yuan", "cost_per_1k_total", "cost_per_1k_cache", "cost_per_1k_new_read", "cost_per_1k_output", "p99_cost_per_1k_total", "p99_cost_per_1k_cache", "p99_cost_per_1k_new_read", "p99_cost_per_1k_output", "local_token_cost_yuan", "baseline_yuan", "savings_yuan", "savings_ratio"})
	for _, d := range dailyAggregate(hours, price) {
		_ = w.Write([]string{
			d.Date,
			strconv.Itoa(d.Hours),
			strconv.FormatInt(d.Requests, 10),
			strconv.FormatInt(d.Prompt, 10),
			strconv.FormatInt(d.Reused, 10),
			strconv.FormatInt(d.NewRead, 10),
			strconv.FormatInt(d.Written, 10),
			strconv.FormatInt(d.TotalTokens, 10),
			strconv.FormatFloat(d.EnergyWh, 'f', 4, 64),
			strconv.FormatFloat(d.EnergyKwh, 'f', 6, 64),
			strconv.FormatFloat(d.AvgPowerW, 'f', 2, 64),
			strconv.FormatFloat(d.IntegratedS, 'f', 1, 64),
			strconv.FormatFloat(d.ObservedS, 'f', 1, 64),
			strconv.FormatFloat(d.Coverage, 'f', 4, 64),
			strconv.FormatFloat(d.PrefillWh, 'f', 4, 64),
			strconv.FormatFloat(d.DecodeWh, 'f', 4, 64),
			strconv.FormatFloat(d.IdleWh, 'f', 4, 64),
			strconv.FormatFloat(d.UnattributedWh, 'f', 4, 64),
			strconv.FormatFloat(d.CacheWh, 'f', 4, 64),
			strconv.FormatFloat(d.NewReadWh, 'f', 4, 64),
			strconv.FormatFloat(d.CostYuan, 'f', 6, 64),
			fnum(d.CostPer1kTotal),
			fnum(d.CostPer1kCache),
			fnum(d.CostPer1kNewRead),
			fnum(d.CostPer1kOutput),
			fnum(d.P99Total),
			fnum(d.P99Cache),
			fnum(d.P99NewRead),
			fnum(d.P99Output),
			strconv.FormatFloat(d.LocalTokenCostYuan, 'f', 6, 64),
			fnum(d.BaselineYuan),
			fnum(d.SavingsYuan),
			fnum(d.SavingsRatio),
		})
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return err
	}
	return writeFileAtomic(path, buf.Bytes(), 0o644)
}
