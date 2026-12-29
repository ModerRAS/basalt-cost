package main

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"time"
)

//go:embed web/index.html
var indexHTML []byte

//go:embed web/settings.html
var settingsHTML []byte

// serveHTTP serves the embedded web UI and the JSON endpoints on ln.
// Every JSON endpoint re-reads samplesPath and re-aggregates on each
// request, so the API always reflects the latest samples file. It returns
// when ctx is cancelled (the listener is closed) or Serve fails.
func serveHTTP(ctx context.Context, ln net.Listener, cfg Config, samplesPath string) error {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(indexHTML)
	})
	mux.HandleFunc("GET /api/hourly.json", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, func() (any, error) {
			samples, err := loadSamples(samplesPath)
			if err != nil {
				return nil, err
			}
			hours := aggregate(samples, cfg)
			if hours == nil {
				hours = []Hourly{}
			}
			return hours, nil
		})
	})
	mux.HandleFunc("GET /api/daily.json", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, func() (any, error) {
			samples, err := loadSamples(samplesPath)
			if err != nil {
				return nil, err
			}
			daily := dailyAggregate(aggregate(samples, cfg), cfg.Price)
			if daily == nil {
				daily = []Daily{}
			}
			return daily, nil
		})
	})
	mux.HandleFunc("GET /api/summary.json", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, func() (any, error) {
			samples, err := loadSamples(samplesPath)
			if err != nil {
				return nil, err
			}
			return buildSummary(cfg, samples, aggregate(samples, cfg)), nil
		})
	})
	mux.HandleFunc("GET /settings", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(settingsHTML)
	})
	mux.HandleFunc("GET /api/settings.json", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, func() (any, error) {
			stored, _, err := loadSettings(settingsPath(cfg.OutDir))
			if err != nil {
				return nil, err
			}
			enabled, err := autostartEnabled()
			if err != nil {
				return nil, err
			}
			return map[string]any{"stored": stored, "running": runningSettings(cfg), "autostart": enabled}, nil
		})
	})
	mux.HandleFunc("POST /api/settings.json", func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<16))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var s Settings
		if err := json.Unmarshal(body, &s); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := saveSettings(settingsPath(cfg.OutDir), s); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, func() (any, error) { return s, nil })
	})
	mux.HandleFunc("GET /api/autostart.json", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, func() (any, error) {
			enabled, err := autostartEnabled()
			if err != nil {
				return nil, err
			}
			return map[string]bool{"enabled": enabled}, nil
		})
	})
	mux.HandleFunc("POST /api/autostart.json", func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<16))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var req struct {
			Enabled bool `json:"enabled"`
		}
		if err := json.Unmarshal(body, &req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := setAutostart(req.Enabled); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, func() (any, error) { return map[string]bool{"enabled": req.Enabled}, nil })
	})
	mux.HandleFunc("POST /api/restart", func(w http.ResponseWriter, r *http.Request) {
		// Exit and let the tray watchdog relaunch the collector with
		// the newly saved settings. Standalone runs simply stop.
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_, _ = w.Write([]byte("{\"restarting\":true}\n"))
		go func() {
			time.Sleep(300 * time.Millisecond)
			os.Exit(0)
		}()
	})
	mux.HandleFunc("GET /api/db/status.json", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, func() (any, error) { return queryDBStatus(cfg), nil })
	})
	mux.HandleFunc("GET /api/model-prices.json", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, func() (any, error) {
			if cfg.Prices == nil {
				return cfg.ModelPrices, nil
			}
			return cfg.Prices.get(), nil
		})
	})
	mux.HandleFunc("POST /api/model-prices.json", func(w http.ResponseWriter, r *http.Request) {
		if cfg.Prices == nil {
			http.Error(w, "model prices are not editable", http.StatusInternalServerError)
			return
		}
		body, err := io.ReadAll(io.LimitReader(r.Body, 1<<16))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var mp ModelPrices
		if err := json.Unmarshal(body, &mp); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err := cfg.Prices.set(mp); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, func() (any, error) { return cfg.Prices.get(), nil })
	})
	srv := &http.Server{Handler: mux}
	go func() {
		<-ctx.Done()
		_ = srv.Close()
	}()
	err := srv.Serve(ln)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

func writeJSON(w http.ResponseWriter, build func() (any, error)) {
	v, err := build()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(v)
}
