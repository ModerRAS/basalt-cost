package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// Raw state frame: only the fields the accounting needs.
type stateFrame struct {
	Started int64 `json:"started"`
	Totals  struct {
		Requests int64 `json:"requests"`
		Prompt   int64 `json:"prompt"`
		Reused   int64 `json:"reused"`
		Written  int64 `json:"written"`
	} `json:"totals"`
	Hardware struct {
		GPUs []struct {
			Power float64 `json:"power"`
		} `json:"gpus"`
	} `json:"hardware"`
	Slots []struct {
		State        string `json:"state"`
		IsProcessing bool   `json:"is_processing"`
	} `json:"slots"`
}

// collect connects to api/state/stream, appends one Sample per frame to
// samples.jsonl, and rewrites reports every cfg.FlushEvery. It reconnects
// with backoff until ctx is cancelled.
func collect(ctx context.Context, cfg Config) error {
	if err := os.MkdirAll(filepath.Dir(cfg.SamplesPath), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(cfg.SamplesPath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	enc := json.NewEncoder(f)
	client := &http.Client{}
	backoff := 2 * time.Second
	var lastFlush time.Time
	for {
		if ctx.Err() != nil {
			return nil
		}
		err := streamOnce(ctx, client, cfg, func(s Sample) error {
			if err := enc.Encode(s); err != nil {
				return err
			}
			if time.Since(lastFlush) >= cfg.FlushEvery {
				lastFlush = time.Now()
				if err := flushReports(cfg, cfg.SamplesPath); err != nil {
					log.Printf("flush: %v", err)
				}
			}
			return nil
		})
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			log.Printf("stream: %v (retry in %s)", err, backoff)
		}
		t := time.NewTimer(backoff)
		select {
		case <-ctx.Done():
			t.Stop()
			return nil
		case <-t.C:
		}
		if backoff < 30*time.Second {
			backoff *= 2
		}
	}
}

func streamOnce(ctx context.Context, client *http.Client, cfg Config, emit func(Sample) error) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cfg.URL+"/api/state/stream", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "text/event-stream")
	if cfg.Key != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.Key)
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("GET /api/state/stream: %s", resp.Status)
	}
	sc := bufio.NewScanner(resp.Body)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		line := sc.Text()
		if len(line) < 6 || line[:5] != "data:" {
			continue
		}
		var fr stateFrame
		if err := json.Unmarshal([]byte(line[5:]), &fr); err != nil {
			continue
		}
		power := cfg.ExtraPowerW
		for _, g := range fr.Hardware.GPUs {
			power += g.Power
		}
		var prefillSlots, decodeSlots int
		for _, s := range fr.Slots {
			switch s.State {
			case "reading", "prefill":
				prefillSlots++
			case "generating", "decode", "decoding":
				decodeSlots++
			}
		}
		if err := emit(Sample{
			Ts:           time.Now(),
			PhaseKnown:   true,
			PrefillSlots: prefillSlots,
			DecodeSlots:  decodeSlots,
			Requests:     fr.Totals.Requests,
			Prompt:       fr.Totals.Prompt,
			Reused:       fr.Totals.Reused,
			Written:      fr.Totals.Written,
			PowerW:       power,
			GPUCount:     len(fr.Hardware.GPUs),
			Started:      fr.Started,
		}); err != nil {
			return err
		}
	}
	return sc.Err()
}
