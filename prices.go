package main

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sync"
)

// ModelPrices are the model's original (vendor) prices in CNY per 1M tokens.
// The prompt is partitioned into cached (reused) and uncached (new-read)
// tokens, so each token is priced exactly once: uncached tokens pay the
// input price plus the cache-write price (they are stored into the cache
// on first read), cached tokens pay only the cache-read price, and output
// tokens pay the output price.
type ModelPrices struct {
	InputPerM      float64 `json:"input_per_m"`
	CacheReadPerM  float64 `json:"cache_read_per_m"`
	CacheWritePerM float64 `json:"cache_write_per_m"`
	OutputPerM     float64 `json:"output_per_m"`
}

func (p ModelPrices) configured() bool {
	return p.InputPerM > 0 || p.CacheReadPerM > 0 || p.CacheWritePerM > 0 || p.OutputPerM > 0
}

func (p ModelPrices) validate() error {
	for _, v := range []float64{p.InputPerM, p.CacheReadPerM, p.CacheWritePerM, p.OutputPerM} {
		if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 {
			return fmt.Errorf("model prices must be finite and >= 0")
		}
	}
	return nil
}

// baselineYuan prices a bucket's tokens at the model prices.
func baselineYuan(p ModelPrices, newRead, reused, written int64) float64 {
	return (float64(newRead)*(p.InputPerM+p.CacheWritePerM) + float64(reused)*p.CacheReadPerM + float64(written)*p.OutputPerM) / 1e6
}

// priceStore is a mutex-guarded, file-backed ModelPrices. The web UI edits
// it through POST /api/model-prices.json; the collector reads it live on
// every aggregation, so a saved price applies without a restart.
type priceStore struct {
	mu   sync.Mutex
	path string
	cur  ModelPrices
}

func loadPriceStore(path string) (*priceStore, error) {
	s := &priceStore{path: path}
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return s, nil
		}
		return nil, err
	}
	if err := json.Unmarshal(data, &s.cur); err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	if err := s.cur.validate(); err != nil {
		return nil, fmt.Errorf("reading %s: %w", path, err)
	}
	return s, nil
}

func (s *priceStore) get() ModelPrices {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cur
}

func (s *priceStore) set(p ModelPrices) error {
	if err := p.validate(); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(s.path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(p, "", "  ")
	if err != nil {
		return err
	}
	if err := writeFileAtomic(s.path, append(data, '\n'), 0o644); err != nil {
		return err
	}
	s.cur = p
	return nil
}
