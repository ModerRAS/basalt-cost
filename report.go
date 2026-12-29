package main

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"html/template"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"time"
)

// flushReports aggregates samples.jsonl into hourly.csv, summary.json and
// report.html under cfg.OutDir. Safe to call repeatedly while collecting;
// every file is written to a .tmp sibling and renamed, so a reader never
// sees a half-written report.
func flushReports(cfg Config, samplesPath string) error {
	samples, err := loadSamples(samplesPath)
	if err != nil {
		return err
	}
	hours := aggregate(samples, cfg)
	if err := os.MkdirAll(cfg.OutDir, 0o755); err != nil {
		return err
	}
	if err := writeCSV(filepath.Join(cfg.OutDir, "hourly.csv"), hours); err != nil {
		return err
	}
	if err := writeDaily(filepath.Join(cfg.OutDir, "daily.csv"), hours, cfg.Price); err != nil {
		return err
	}
	if err := writeSummary(filepath.Join(cfg.OutDir, "summary.json"), cfg, samples, hours); err != nil {
		return err
	}
	if err := writeHTML(filepath.Join(cfg.OutDir, "report.html"), cfg, hours); err != nil {
		return err
	}
	// SQLite mirror last, after the files: a failure here is a warning
	// only and must not interrupt collection.
	if err := writeAggregatesToSQLite(cfg, hours, dailyAggregate(hours, cfg.Price)); err != nil {
		log.Printf("sqlite: %v", err)
	}
	return nil
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, perm); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func fnum(v *float64) string {
	if v == nil {
		return ""
	}
	return strconv.FormatFloat(*v, 'f', 6, 64)
}

func writeCSV(path string, hours []Hourly) error {
	var buf bytes.Buffer
	w := csv.NewWriter(&buf)
	_ = w.Write([]string{"hour", "requests", "prompt_tokens", "reused_tokens", "new_read_tokens", "output_tokens", "total_tokens", "energy_wh", "energy_kwh", "avg_power_w", "integrated_s", "observed_s", "coverage", "gaps", "resets", "samples", "prefill_wh", "decode_wh", "idle_wh", "unattributed_wh", "cache_wh", "new_read_wh", "cost_yuan", "cost_per_1k_total", "cost_per_1k_cache", "cost_per_1k_new_read", "cost_per_1k_output", "local_token_cost_yuan", "baseline_yuan", "savings_yuan", "savings_ratio"})
	for _, h := range hours {
		_ = w.Write([]string{
			h.Hour.Format("2006-01-02 15:04:05 -0700"),
			strconv.FormatInt(h.Requests, 10),
			strconv.FormatInt(h.Prompt, 10),
			strconv.FormatInt(h.Reused, 10),
			strconv.FormatInt(h.NewRead, 10),
			strconv.FormatInt(h.Written, 10),
			strconv.FormatInt(h.TotalTokens, 10),
			strconv.FormatFloat(h.EnergyWh, 'f', 4, 64),
			strconv.FormatFloat(h.EnergyKwh, 'f', 6, 64),
			strconv.FormatFloat(h.AvgPowerW, 'f', 2, 64),
			strconv.FormatFloat(h.IntegratedS, 'f', 1, 64),
			strconv.FormatFloat(h.ObservedS, 'f', 1, 64),
			strconv.FormatFloat(h.Coverage, 'f', 4, 64),
			strconv.Itoa(h.Gaps),
			strconv.Itoa(h.Resets),
			strconv.Itoa(h.Samples),
			strconv.FormatFloat(h.PrefillWh, 'f', 4, 64),
			strconv.FormatFloat(h.DecodeWh, 'f', 4, 64),
			strconv.FormatFloat(h.IdleWh, 'f', 4, 64),
			strconv.FormatFloat(h.UnattributedWh, 'f', 4, 64),
			strconv.FormatFloat(h.CacheWh, 'f', 4, 64),
			strconv.FormatFloat(h.NewReadWh, 'f', 4, 64),
			strconv.FormatFloat(h.CostYuan, 'f', 6, 64),
			fnum(h.CostPer1kTotal),
			fnum(h.CostPer1kCache),
			fnum(h.CostPer1kNewRead),
			fnum(h.CostPer1kOutput),
			strconv.FormatFloat(h.LocalTokenCostYuan, 'f', 6, 64),
			fnum(h.BaselineYuan),
			fnum(h.SavingsYuan),
			fnum(h.SavingsRatio),
		})
	}
	w.Flush()
	if err := w.Error(); err != nil {
		return err
	}
	return writeFileAtomic(path, buf.Bytes(), 0o644)
}

type summary struct {
	GeneratedAt        time.Time    `json:"generated_at"`
	PriceCNYPerKwh     float64      `json:"price_cny_per_kwh"`
	Hours              int          `json:"hours"`
	Samples            int          `json:"samples"`
	Requests           int64        `json:"requests"`
	PromptTokens       int64        `json:"prompt_tokens"`
	ReusedTokens       int64        `json:"reused_tokens"`
	NewReadTokens      int64        `json:"new_read_tokens"`
	OutputTokens       int64        `json:"output_tokens"`
	TotalTokens        int64        `json:"total_tokens"`
	EnergyWh           float64      `json:"energy_wh"`
	EnergyKwh          float64      `json:"energy_kwh"`
	AvgPowerW          float64      `json:"avg_power_w"`
	IntegratedS        float64      `json:"integrated_s"`
	ObservedS          float64      `json:"observed_s"`
	Coverage           float64      `json:"coverage"`
	Gaps               int          `json:"gaps"`
	Resets             int          `json:"resets"`
	PrefillWh          float64      `json:"prefill_wh"`
	DecodeWh           float64      `json:"decode_wh"`
	IdleWh             float64      `json:"idle_wh"`
	UnattributedWh     float64      `json:"unattributed_wh"`
	CacheWh            float64      `json:"cache_wh"`
	NewReadWh          float64      `json:"new_read_wh"`
	CostYuan           float64      `json:"cost_yuan"`
	CostPer1kTotal     *float64     `json:"cost_per_1k_total,omitempty"`
	CostPer1kCache     *float64     `json:"cost_per_1k_cache,omitempty"`
	CostPer1kNewRead   *float64     `json:"cost_per_1k_new_read,omitempty"`
	CostPer1kOutput    *float64     `json:"cost_per_1k_output,omitempty"`
	LocalTokenCostYuan float64      `json:"local_token_cost_yuan"`
	BaselineYuan       *float64     `json:"baseline_yuan,omitempty"`
	SavingsYuan        *float64     `json:"savings_yuan,omitempty"`
	SavingsRatio       *float64     `json:"savings_ratio,omitempty"`
	ModelPrices        *ModelPrices `json:"model_prices,omitempty"`
}

// buildSummary aggregates hourly buckets into the summary payload shared
// by summary.json on disk and GET /api/summary.json.
func buildSummary(cfg Config, samples []Sample, hours []Hourly) summary {
	s := summary{GeneratedAt: time.Now(), PriceCNYPerKwh: cfg.Price, Hours: len(hours), Samples: len(samples)}
	for _, h := range hours {
		s.Requests += h.Requests
		s.PromptTokens += h.Prompt
		s.ReusedTokens += h.Reused
		s.NewReadTokens += h.NewRead
		s.OutputTokens += h.Written
		s.TotalTokens += h.TotalTokens
		s.EnergyWh += h.EnergyWh
		s.IntegratedS += h.IntegratedS
		s.ObservedS += h.ObservedS
		s.Gaps += h.Gaps
		s.Resets += h.Resets
		s.CostYuan += h.CostYuan
		s.PrefillWh += h.PrefillWh
		s.DecodeWh += h.DecodeWh
		s.LocalTokenCostYuan += h.LocalTokenCostYuan
		if h.BaselineYuan != nil {
			if s.BaselineYuan == nil {
				v := 0.0
				s.BaselineYuan = &v
			}
			*s.BaselineYuan += *h.BaselineYuan
		}
		s.IdleWh += h.IdleWh
		s.UnattributedWh += h.UnattributedWh
		s.CacheWh += h.CacheWh
		s.NewReadWh += h.NewReadWh
	}
	s.EnergyKwh = s.EnergyWh / 1000
	if s.IntegratedS > 0 {
		s.AvgPowerW = s.EnergyWh * 3600 / s.IntegratedS
	}
	if s.ObservedS > 0 {
		s.Coverage = s.IntegratedS / s.ObservedS
	}
	if s.PrefillWh > 0 {
		s.CostPer1kCache = per1k(s.CacheWh/1000*cfg.Price, s.ReusedTokens)
		s.CostPer1kNewRead = per1k(s.NewReadWh/1000*cfg.Price, s.NewReadTokens)
	}
	if s.DecodeWh > 0 {
		s.CostPer1kOutput = per1k(s.DecodeWh/1000*cfg.Price, s.OutputTokens)
	}
	if s.PrefillWh+s.DecodeWh > 0 {
		s.CostPer1kTotal = per1k((s.PrefillWh+s.DecodeWh)/1000*cfg.Price, s.TotalTokens)
	}
	if s.BaselineYuan != nil && *s.BaselineYuan > 0 {
		sv := *s.BaselineYuan - s.LocalTokenCostYuan
		s.SavingsYuan = &sv
		r := 1 - s.LocalTokenCostYuan / *s.BaselineYuan
		s.SavingsRatio = &r
	}
	if mp := cfg.currentPrices(); mp.configured() {
		s.ModelPrices = &mp
	}
	return s
}

func writeSummary(path string, cfg Config, samples []Sample, hours []Hourly) error {
	s := buildSummary(cfg, samples, hours)
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return writeFileAtomic(path, append(data, '\n'), 0o644)
}

const htmlTmpl = `<!DOCTYPE html><html lang="zh-CN"><head><meta charset="utf-8"><meta http-equiv="refresh" content="15"><title>Basalt 每小时 Token 与功耗成本</title><style>body{font-family:system-ui,sans-serif;margin:24px}table{border-collapse:collapse}th,td{border:1px solid #ccc;padding:4px 8px;text-align:right}th{text-align:left}.cards{display:flex;gap:16px;flex-wrap:wrap}.card{border:1px solid #ccc;border-radius:8px;padding:12px}.card b{font-size:20px;display:block}</style></head><body><h1>Basalt 每小时 Token 与功耗成本</h1><p>生成于 {{.GeneratedAt}} · 电价 {{printf "%.2f" .Price}} 元/kWh · 覆盖率 {{printf "%.1f%%" (mul .Coverage 100)}}（integrated/observed，断流超过 max-gap 的区间不计能量）</p><div class="cards"><div class="card">总 Token<b>{{.TotalTokens}}</b></div><div class="card">用电<b>{{printf "%.4f" .EnergyKwh}} kWh</b></div><div class="card">电费<b>{{printf "%.4f" .CostYuan}} 元</b></div><div class="card">每 1k 总 Token<b>{{if .HasCost}}{{printf "%.4f" .CostPer1kTotal}}{{else}}-{{end}} 元</b></div><div class="card">每 Token<b>{{if .HasCost}}{{printf "%.6f" (div .CostPer1kTotal 1000)}}{{else}}-{{end}} 元</b></div></div><table><tr><th>小时</th><th>请求</th><th>Prompt</th><th>复用</th><th>新读</th><th>输出</th><th>总 Token</th><th>Wh</th><th>平均功率 W</th><th>覆盖</th><th>电费 元</th><th>每 1k 总 Token 元</th><th>每 1k 新读 元</th><th>每 1k 缓存 元</th><th>每 1k 输出 元</th></tr>{{range .Rows}}<tr><td>{{.Hour}}</td><td>{{.Requests}}</td><td>{{.Prompt}}</td><td>{{.Reused}}</td><td>{{.NewRead}}</td><td>{{.Written}}</td><td>{{.TotalTokens}}</td><td>{{printf "%.2f" .EnergyWh}}</td><td>{{printf "%.1f" .AvgPowerW}}</td><td>{{printf "%.1f%%" (mul .Coverage 100)}}</td><td>{{printf "%.4f" .CostYuan}}</td><td>{{if .HasCost}}{{printf "%.6f" .CostPer1kTotal}}{{else}}-{{end}}</td><td>{{if .HasNewRead}}{{printf "%.6f" .CostPer1kNewRead}}{{else}}-{{end}}</td><td>{{if .HasCache}}{{printf "%.6f" .CostPer1kCache}}{{else}}-{{end}}</td><td>{{if .HasOutput}}{{printf "%.6f" .CostPer1kOutput}}{{else}}-{{end}}</td></tr>{{end}}</table><p>注：每 1k 成本按阶段能量分摊：缓存输入按缓存 Wh、未缓存输入（新读）按新读 Wh、输出按生成 Wh，空闲与未分摊能量不计入任何分项。</p><h2>每日汇总</h2><table><tr><th>日期</th><th>小时数</th><th>总 Token</th><th>电费 元</th><th>新读 平均/1k 元</th><th>新读 p99/1k 元</th><th>缓存 平均/1k 元</th><th>缓存 p99/1k 元</th><th>输出 平均/1k 元</th><th>输出 p99/1k 元</th></tr>{{range .Daily}}<tr><td>{{.Date}}</td><td>{{.Hours}}</td><td>{{.TotalTokens}}</td><td>{{printf "%.4f" .CostYuan}}</td><td>{{if .HasNewRead}}{{printf "%.6f" .CostPer1kNewRead}}{{else}}-{{end}}</td><td>{{if .P99NewRead}}{{printf "%.6f" .P99NewRead}}{{else}}-{{end}}</td><td>{{if .HasCache}}{{printf "%.6f" .CostPer1kCache}}{{else}}-{{end}}</td><td>{{if .P99Cache}}{{printf "%.6f" .P99Cache}}{{else}}-{{end}}</td><td>{{if .HasOutput}}{{printf "%.6f" .CostPer1kOutput}}{{else}}-{{end}}</td><td>{{if .P99Output}}{{printf "%.6f" .P99Output}}{{else}}-{{end}}</td></tr>{{end}}</table><p>每日平均 = 全天电费 ÷ 全天该类 token（按量加权）；p99 = 当天各小时该成本的 99 分位（最近秩）。</p></body></html>`

func writeHTML(path string, cfg Config, hours []Hourly) error {
	type row struct {
		Hour                                                              time.Time
		Requests, Prompt, Reused, NewRead, Written, TotalTokens           int64
		EnergyWh, AvgPowerW, Coverage, CostYuan                           float64
		CostPer1kTotal, CostPer1kNewRead, CostPer1kCache, CostPer1kOutput float64
		HasCost, HasNewRead, HasCache, HasOutput                          bool
	}
	rows := make([]row, 0, len(hours))
	for _, h := range hours {
		var cpt, cnew, cca, cout float64
		var has, hasNew, hasCa, hasOut bool
		if h.CostPer1kTotal != nil {
			cpt = *h.CostPer1kTotal
			has = true
		}
		if h.CostPer1kNewRead != nil {
			cnew = *h.CostPer1kNewRead
			hasNew = true
		}
		if h.CostPer1kCache != nil {
			cca = *h.CostPer1kCache
			hasCa = true
		}
		if h.CostPer1kOutput != nil {
			cout = *h.CostPer1kOutput
			hasOut = true
		}
		rows = append(rows, row{Hour: h.Hour, Requests: h.Requests, Prompt: h.Prompt, Reused: h.Reused, NewRead: h.NewRead, Written: h.Written, TotalTokens: h.TotalTokens, EnergyWh: h.EnergyWh, AvgPowerW: h.AvgPowerW, Coverage: h.Coverage, CostYuan: h.CostYuan, CostPer1kTotal: cpt, CostPer1kNewRead: cnew, CostPer1kCache: cca, CostPer1kOutput: cout, HasCost: has, HasNewRead: hasNew, HasCache: hasCa, HasOutput: hasOut})
	}
	tot := summary{}
	for _, h := range hours {
		tot.TotalTokens += h.TotalTokens
		tot.EnergyWh += h.EnergyWh
		tot.CostYuan += h.CostYuan
	}
	tot.EnergyKwh = tot.EnergyWh / 1000
	var cov float64
	if len(hours) > 0 {
		var integ, obs float64
		for _, h := range hours {
			integ += h.IntegratedS
			obs += h.ObservedS
		}
		if obs > 0 {
			cov = integ / obs
		}
	}
	var cptVal float64
	var hasCost bool
	if cpt := per1k(tot.CostYuan, tot.TotalTokens); cpt != nil {
		cptVal = *cpt
		hasCost = true
	}
	t, err := template.New("r").Funcs(template.FuncMap{"mul": func(a, b float64) float64 { return a * b }, "div": func(a, b float64) float64 {
		if b == 0 {
			return 0
		}
		return a / b
	}}).Parse(htmlTmpl)
	if err != nil {
		return err
	}
	var buf bytes.Buffer
	type drow struct {
		Date                                                        string
		Hours                                                       int
		TotalTokens                                                 int64
		CostYuan, CostPer1kNewRead, CostPer1kCache, CostPer1kOutput float64
		HasNewRead, HasCache, HasOutput                             bool
		P99NewRead, P99Cache, P99Output                             float64
	}
	drows := make([]drow, 0)
	for _, d := range dailyAggregate(hours, cfg.Price) {
		dr := drow{Date: d.Date, Hours: d.Hours, TotalTokens: d.TotalTokens, CostYuan: d.CostYuan}
		if d.CostPer1kNewRead != nil {
			dr.CostPer1kNewRead = *d.CostPer1kNewRead
			dr.HasNewRead = true
		}
		if d.CostPer1kCache != nil {
			dr.CostPer1kCache = *d.CostPer1kCache
			dr.HasCache = true
		}
		if d.CostPer1kOutput != nil {
			dr.CostPer1kOutput = *d.CostPer1kOutput
			dr.HasOutput = true
		}
		if d.P99NewRead != nil {
			dr.P99NewRead = *d.P99NewRead
		}
		if d.P99Cache != nil {
			dr.P99Cache = *d.P99Cache
		}
		if d.P99Output != nil {
			dr.P99Output = *d.P99Output
		}
		drows = append(drows, dr)
	}
	if err := t.Execute(&buf, map[string]any{"GeneratedAt": time.Now().Format("2006-01-02 15:04:05"), "Price": cfg.Price, "Coverage": cov, "TotalTokens": tot.TotalTokens, "EnergyKwh": tot.EnergyKwh, "CostYuan": tot.CostYuan, "CostPer1kTotal": cptVal, "HasCost": hasCost, "Rows": rows, "Daily": drows}); err != nil {
		return err
	}
	return writeFileAtomic(path, buf.Bytes(), 0o644)
}
