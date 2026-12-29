package main

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"time"
)

// Config carries every knob the collector and the aggregator need.
type Config struct {
	CacheWeight     float64 // weight of a reused token vs a new-read token in prefill energy split
	URL             string
	Key             string
	Price           float64 // CNY per kWh
	OutDir          string
	SamplesPath     string
	Input           string
	Duration        time.Duration
	MaxGap          time.Duration
	ExtraPowerW     float64
	FlushEvery      time.Duration
	TZName          string
	TZ              *time.Location
	Serve           string      // listen address for the read-only report HTTP server, e.g. 0.0.0.0:8089
	DBPath          string      // SQLite mirror of the aggregates; "" disables the database
	ModelPricesPath string      // model-prices.json file (default: <out>/model-prices.json)
	ModelPrices     ModelPrices // fallback when Prices is nil (tests, -input without store)
	Prices          *priceStore // live model prices; takes precedence over ModelPrices
}

// currentPrices returns the live model prices, or the static fallback.
func (c Config) currentPrices() ModelPrices {
	if c.Prices != nil {
		return c.Prices.get()
	}
	return c.ModelPrices
}

// Sample is one compacted state-stream frame, the unit of samples.jsonl.
// Totals are the server's cumulative counters at Ts; PowerW is the sum of
// all GPUs' instantaneous draw (W) at Ts, plus ExtraPowerW when set.
type Sample struct {
	PhaseKnown   bool      `json:"phase_known,omitempty"` // slots were parsed; absent in pre-phase samples
	PrefillSlots int       `json:"prefill_slots,omitempty"`
	DecodeSlots  int       `json:"decode_slots,omitempty"`
	Ts           time.Time `json:"ts"`
	Requests     int64     `json:"requests"`
	Prompt       int64     `json:"prompt"`
	Reused       int64     `json:"reused"`
	Written      int64     `json:"written"`
	PowerW       float64   `json:"power_w"`
	GPUCount     int       `json:"gpu_count"`
	Started      int64     `json:"started"` // server start epoch (s); changes on restart
}

// Hourly is one hour bucket. Energy is integrated over intervals that
// START in this hour; token deltas are booked to the hour of the sample
// that first shows them. At 1 Hz the two conventions differ by <1 s.
type Hourly struct {
	Hour               time.Time `json:"hour"`
	Requests           int64     `json:"requests"`
	Prompt             int64     `json:"prompt_tokens"`
	Reused             int64     `json:"reused_tokens"`
	NewRead            int64     `json:"new_read_tokens"`
	Written            int64     `json:"output_tokens"`
	TotalTokens        int64     `json:"total_tokens"`
	EnergyWh           float64   `json:"energy_wh"`
	EnergyKwh          float64   `json:"energy_kwh"`
	AvgPowerW          float64   `json:"avg_power_w"`
	IntegratedS        float64   `json:"integrated_s"`
	ObservedS          float64   `json:"observed_s"`
	Coverage           float64   `json:"coverage"`
	Gaps               int       `json:"gaps"`
	Resets             int       `json:"resets"`
	Samples            int       `json:"samples"`
	PrefillWh          float64   `json:"prefill_wh"`
	DecodeWh           float64   `json:"decode_wh"`
	IdleWh             float64   `json:"idle_wh"`
	UnattributedWh     float64   `json:"unattributed_wh"` // energy from pre-phase samples
	CacheWh            float64   `json:"cache_wh"`        // prefill energy attributed to reused tokens
	NewReadWh          float64   `json:"new_read_wh"`     // prefill energy attributed to new-read tokens
	CostYuan           float64   `json:"cost_yuan"`
	CostPer1kTotal     *float64  `json:"cost_per_1k_total,omitempty"`
	CostPer1kCache     *float64  `json:"cost_per_1k_cache,omitempty"`
	CostPer1kNewRead   *float64  `json:"cost_per_1k_new_read,omitempty"`
	CostPer1kOutput    *float64  `json:"cost_per_1k_output,omitempty"`
	LocalTokenCostYuan float64   `json:"local_token_cost_yuan"`   // (prefill+decode) Wh * price, token-attributed only
	BaselineYuan       *float64  `json:"baseline_yuan,omitempty"` // tokens at model prices
	SavingsYuan        *float64  `json:"savings_yuan,omitempty"`
	SavingsRatio       *float64  `json:"savings_ratio,omitempty"` // 1 - localTokenCost/baseline
}

func hourKey(t time.Time, loc *time.Location) time.Time {
	t = t.In(loc)
	return time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), 0, 0, 0, loc)
}

func per1k(cost float64, tokens int64) *float64 {
	if tokens <= 0 {
		return nil
	}
	v := cost / float64(tokens) * 1000
	return &v
}

// aggregate folds raw samples (already sorted by Ts) into hourly buckets.
// Intervals longer than maxGap contribute observed time but no energy
// (the draw during the gap is unknown, never guessed). A cumulative
// counter moving backwards, or the server's Started changing, means the
// server restarted: token deltas for that interval are dropped and the
// hour records a reset. Energy integration is unaffected by restarts.
func aggregate(samples []Sample, cfg Config) []Hourly {
	buckets := map[time.Time]*Hourly{}
	order := []time.Time{}
	get := func(t time.Time) *Hourly {
		k := hourKey(t, cfg.TZ)
		if b, ok := buckets[k]; ok {
			return b
		}
		b := &Hourly{Hour: k}
		buckets[k] = b
		order = append(order, k)
		return b
	}
	for _, s := range samples {
		get(s.Ts).Samples++
	}
	for i := 1; i < len(samples); i++ {
		prev, cur := samples[i-1], samples[i]
		dt := cur.Ts.Sub(prev.Ts).Seconds()
		if dt <= 0 {
			continue
		}
		// Energy: trapezoid over the interval, booked to its start hour.
		start := get(prev.Ts)
		start.ObservedS += dt
		if dt <= cfg.MaxGap.Seconds() {
			wh := (prev.PowerW + cur.PowerW) / 2 * dt / 3600
			start.EnergyWh += wh
			start.IntegratedS += dt
			// Attribute the interval's energy by the phase of the slots at
			// its start: reading/prefill slots vs generating/decode slots.
			if !prev.PhaseKnown {
				start.UnattributedWh += wh
			} else if active := prev.PrefillSlots + prev.DecodeSlots; active == 0 {
				start.IdleWh += wh
			} else {
				pre := wh * float64(prev.PrefillSlots) / float64(active)
				start.PrefillWh += pre
				start.DecodeWh += wh - pre
				// Split prefill energy between cached and new-read tokens by
				// this interval's token deltas. A reused token only hits the
				// KV cache (no weight read), so it weighs CacheWeight
				// (default 0: cached tokens cost nothing).
				wNew := float64(max(0, (cur.Prompt-prev.Prompt)-(cur.Reused-prev.Reused)))
				wCache := cfg.CacheWeight * float64(max(0, cur.Reused-prev.Reused))
				if wNew+wCache > 0 {
					start.CacheWh += pre * wCache / (wNew + wCache)
					start.NewReadWh += pre * wNew / (wNew + wCache)
				} else {
					start.NewReadWh += pre
				}
			}
		} else {
			start.Gaps++
		}
		// Tokens: delta booked to the hour of the sample showing it.
		d := get(cur.Ts)
		if cur.Started != 0 && prev.Started != 0 && cur.Started != prev.Started ||
			cur.Requests < prev.Requests || cur.Prompt < prev.Prompt ||
			cur.Reused < prev.Reused || cur.Written < prev.Written {
			d.Resets++
			continue
		}
		d.Requests += cur.Requests - prev.Requests
		d.Prompt += cur.Prompt - prev.Prompt
		d.Reused += cur.Reused - prev.Reused
		d.Written += cur.Written - prev.Written
	}
	out := make([]Hourly, 0, len(order))
	for _, k := range order {
		b := buckets[k]
		b.NewRead = b.Prompt - b.Reused
		if b.NewRead < 0 {
			b.NewRead = 0
		}
		b.TotalTokens = b.Prompt + b.Written
		b.EnergyKwh = b.EnergyWh / 1000
		if b.IntegratedS > 0 {
			b.AvgPowerW = b.EnergyWh * 3600 / b.IntegratedS
		}
		if b.ObservedS > 0 {
			b.Coverage = b.IntegratedS / b.ObservedS
		}
		b.CostYuan = b.EnergyKwh * cfg.Price
		// Prices are per-phase: each class is charged only the energy of
		// the time slices it actually used. Idle and unattributed energy
		// are never charged to a token class. A class with phase energy
		// attributed but zero tokens gets a nil price; a class with
		// tokens but no attributed phase energy (e.g. cached tokens at
		// cache-weight 0) gets price 0.
		if b.PrefillWh > 0 {
			b.CostPer1kCache = per1k(b.CacheWh/1000*cfg.Price, b.Reused)
			b.CostPer1kNewRead = per1k(b.NewReadWh/1000*cfg.Price, b.NewRead)
		}
		if b.DecodeWh > 0 {
			b.CostPer1kOutput = per1k(b.DecodeWh/1000*cfg.Price, b.Written)
		}
		if b.PrefillWh+b.DecodeWh > 0 {
			b.CostPer1kTotal = per1k((b.PrefillWh+b.DecodeWh)/1000*cfg.Price, b.TotalTokens)
		}
		b.LocalTokenCostYuan = (b.PrefillWh + b.DecodeWh) / 1000 * cfg.Price
		if mp := cfg.currentPrices(); mp.configured() {
			if base := baselineYuan(mp, b.NewRead, b.Reused, b.Written); base > 0 {
				b.BaselineYuan = &base
				sv := base - b.LocalTokenCostYuan
				b.SavingsYuan = &sv
				r := 1 - b.LocalTokenCostYuan/base
				b.SavingsRatio = &r
			}
		}
		out = append(out, *b)
	}
	return out
}

// loadSamples reads samples.jsonl, skipping blank and malformed lines.
func loadSamples(path string) ([]Sample, error) {
	f, err := os.Open(path)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	defer f.Close()
	var out []Sample
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		line := sc.Bytes()
		if len(line) == 0 {
			continue
		}
		var s Sample
		if err := json.Unmarshal(line, &s); err != nil {
			continue
		}
		out = append(out, s)
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	return out, nil
}
