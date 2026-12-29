// Command basalt-cost polls a Basalt server's api/state/stream (SSE, ~1 Hz),
// records one compact sample per frame to samples.jsonl, and aggregates
// token consumption and GPU energy into hourly buckets.
//
// Energy: trapezoidal integration of summed GPU power (W) over sample
// intervals. Token deltas: differences of the server's cumulative totals
// between consecutive samples. Cost: kWh * electricity price (default 0.83
// CNY/kWh). See README.md for the exact accounting rules.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"
)

func main() {
	var cfg Config
	flag.StringVar(&cfg.URL, "url", "http://127.0.0.1:8088", "Basalt server base URL")
	flag.StringVar(&cfg.Key, "key", "", "optional Bearer API key")
	flag.Float64Var(&cfg.Price, "price", 0.83, "electricity price in CNY per kWh")
	flag.Float64Var(&cfg.CacheWeight, "cache-weight", 0, "weight of a cached (reused) token vs a new-read token when splitting prefill energy; 0 = cached tokens are free (they only hit KV cache)")
	flag.StringVar(&cfg.OutDir, "out", "data", "output directory for reports")
	flag.StringVar(&cfg.SamplesPath, "samples", "", "samples file (default: <out>/samples.jsonl)")
	flag.StringVar(&cfg.Input, "input", "", "report-only mode: aggregate this samples.jsonl and exit")
	flag.DurationVar(&cfg.Duration, "duration", 0, "collect for this long, then flush and exit (0 = until SIGINT/SIGTERM)")
	flag.DurationVar(&cfg.MaxGap, "max-gap", 10*time.Second, "integrate energy only for intervals no longer than this")
	flag.Float64Var(&cfg.ExtraPowerW, "extra-power-w", 0, "constant extra power (W, e.g. CPU/PSU estimate) added to GPU power")
	flag.DurationVar(&cfg.FlushEvery, "flush-every", 60*time.Second, "rewrite hourly reports this often while collecting")
	flag.StringVar(&cfg.TZName, "tz", "Local", "IANA timezone for hour buckets (e.g. Asia/Shanghai)")
	flag.StringVar(&cfg.Serve, "serve", "", "listen address for the report HTTP server (e.g. 127.0.0.1:8089); empty disables the server")
	flag.StringVar(&cfg.DBPath, "db", "", "SQLite file mirroring hourly/daily aggregates (default: <out>/basalt-cost.db); empty disables the database")
	flag.StringVar(&cfg.ModelPricesPath, "model-prices", "", "model price file (default: <out>/model-prices.json); web UI edits it live")
	var mp ModelPrices
	flag.Float64Var(&mp.InputPerM, "model-input-per-m", 0, "model price for uncached input tokens, CNY per 1M")
	flag.Float64Var(&mp.CacheReadPerM, "model-cache-read-per-m", 0, "model price for cached input tokens, CNY per 1M")
	flag.Float64Var(&mp.CacheWritePerM, "model-cache-write-per-m", 0, "model price for cache-write tokens, CNY per 1M")
	flag.Float64Var(&mp.OutputPerM, "model-output-per-m", 0, "model price for output tokens, CNY per 1M")
	flag.Parse()

	// settings.json fills in every knob the user did not pass on the
	// command line; explicit flags always win.
	explicit := map[string]bool{}
	flag.Visit(func(f *flag.Flag) { explicit[f.Name] = true })
	if s, ok, err := loadSettings(settingsPath(cfg.OutDir)); err != nil {
		log.Fatalf("settings: %v", err)
	} else if ok {
		if err := s.validate(); err != nil {
			log.Fatalf("settings %s: %v", settingsPath(cfg.OutDir), err)
		}
		applySettings(&cfg, s, explicit)
	}

	// -db default applies unless the flag was given explicitly, so
	// -db "" is the way to disable the database.
	dbSet := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == "db" {
			dbSet = true
		}
	})
	if !dbSet {
		cfg.DBPath = cfg.OutDir + string(os.PathSeparator) + "basalt-cost.db"
	}

	loc, err := time.LoadLocation(cfg.TZName)
	if err != nil {
		log.Fatalf("bad -tz %q: %v", cfg.TZName, err)
	}
	cfg.TZ = loc
	if cfg.SamplesPath == "" {
		cfg.SamplesPath = cfg.OutDir + string(os.PathSeparator) + "samples.jsonl"
	}
	if cfg.ModelPricesPath == "" {
		cfg.ModelPricesPath = cfg.OutDir + string(os.PathSeparator) + "model-prices.json"
	}
	store, err := loadPriceStore(cfg.ModelPricesPath)
	if err != nil {
		log.Fatalf("model prices: %v", err)
	}
	merged := store.get()
	seen := false
	flag.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "model-input-per-m":
			merged.InputPerM = mp.InputPerM
			seen = true
		case "model-cache-read-per-m":
			merged.CacheReadPerM = mp.CacheReadPerM
			seen = true
		case "model-cache-write-per-m":
			merged.CacheWritePerM = mp.CacheWritePerM
			seen = true
		case "model-output-per-m":
			merged.OutputPerM = mp.OutputPerM
			seen = true
		}
	})
	if seen {
		if err := store.set(merged); err != nil {
			log.Fatalf("model prices: %v", err)
		}
	}
	cfg.Prices = store
	cfg.URL = strings.TrimRight(cfg.URL, "/")
	if cfg.Price < 0 || cfg.MaxGap <= 0 || cfg.FlushEvery <= 0 {
		log.Fatal("invalid -price, -max-gap or -flush-every")
	}

	// Pre-validate the listen address before any collection or flush work:
	// a bad or occupied address must exit non-zero immediately. The probe
	// listener is handed to the server (or closed when the server is not
	// started in this mode), so the port stays owned by this process.
	var ln net.Listener
	if cfg.Serve != "" {
		ln, err = net.Listen("tcp", cfg.Serve)
		if err != nil {
			log.Fatalf("serve %s: %v", cfg.Serve, err)
		}
	}

	if cfg.Input != "" {
		if err := flushReports(cfg, cfg.Input); err != nil {
			log.Fatalf("report: %v", err)
		}
		fmt.Printf("wrote reports to %s (from %s)\n", cfg.OutDir, cfg.Input)
		if ln != nil {
			// Serve the -input file (not cfg.SamplesPath) and block until
			// Ctrl+C / SIGTERM cancels the context.
			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()
			log.Printf("serve: http://%s (from %s)", cfg.Serve, cfg.Input)
			if err := serveHTTP(ctx, ln, cfg, cfg.Input); err != nil {
				log.Fatalf("serve: %v", err)
			}
		}
		return
	}
	if ln != nil {
		defer ln.Close()
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if cfg.Duration > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, cfg.Duration)
		defer cancel()
	}
	if ln != nil {
		// Collection mode: serve in a goroutine; ctx cancellation (or
		// -duration expiry) closes the listener via serveHTTP.
		go func() {
			if err := serveHTTP(ctx, ln, cfg, cfg.SamplesPath); err != nil {
				log.Printf("serve: %v", err)
			}
		}()
		log.Printf("serve: http://%s", cfg.Serve)
	}
	if err := collect(ctx, cfg); err != nil && ctx.Err() == nil {
		log.Fatalf("collect: %v", err)
	}
	if err := flushReports(cfg, cfg.SamplesPath); err != nil {
		log.Fatalf("final flush: %v", err)
	}
	fmt.Printf("done: reports in %s\n", cfg.OutDir)
}
