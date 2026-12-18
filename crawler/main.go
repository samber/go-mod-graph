// Command crawler fetches go.mod files from a Go module proxy, computes MVS
// dependency graphs for seed modules and refreshes OSV vulnerability data.
// See CLAUDE.md for the data/ contract.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"
)

const (
	defaultProxyURL = "https://proxy.golang.org"
	// 8 parallel requests is polite to proxy.golang.org and still finishes a 10-seed crawl in minutes.
	defaultConcurrency = 8
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		slog.Error("crawl failed", "err", err)
		os.Exit(1)
	}
}

func run(args []string) error {
	fs := flag.NewFlagSet("crawler", flag.ContinueOnError)
	dataDir := fs.String("data", "", "data directory (required)")
	seeds := fs.String("seeds", "", "seeds file (default <data>/seeds.txt)")
	proxyURL := fs.String("proxy", defaultProxyURL, "GOPROXY base URL")
	osvURL := fs.String("osv", defaultOSVURL, "OSV API base URL")
	concurrency := fs.Int("concurrency", defaultConcurrency, "parallel HTTP requests")
	maxNew := fs.Int("max-new-graphs", 0, "stop after this many new graphs (0 = unlimited)")
	skipOSV := fs.Bool("skip-osv", false, "do not refresh @osv.json files")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *dataDir == "" {
		return fmt.Errorf("%w: -data is required", errUsage)
	}
	if *concurrency < 1 {
		return fmt.Errorf("%w: -concurrency must be >= 1", errUsage)
	}
	if *seeds == "" {
		*seeds = filepath.Join(*dataDir, "seeds.txt")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg := Config{DataDir: *dataDir, SeedsFile: *seeds, Concurrency: *concurrency, MaxNewGraphs: *maxNew, SkipOSV: *skipOSV}
	c := NewCrawler(cfg, NewProxy(*proxyURL, HTTPOptions{}), NewOSV(*osvURL, HTTPOptions{}), time.Now)

	start := time.Now()
	st, err := c.Run(ctx)
	slog.Info("crawl finished",
		"duration", time.Since(start).Round(time.Second),
		"seeds", st.Seeds,
		"seeds_failed", st.SeedsFailed.Load(),
		"root_versions", st.RootVersions,
		"graphs_existing", st.GraphsExisting,
		"graphs_written", st.GraphsWritten.Load(),
		"graphs_failed", st.GraphsFailed.Load(),
		"immutable_files_written", st.ImmutableWritten,
		"osv_modules", st.OSVModules,
		"osv_files_written", st.OSVWritten,
		"osv_failed", st.OSVFailed,
	)
	if errors.Is(err, context.Canceled) {
		return fmt.Errorf("interrupted: %w", err)
	}
	return err
}
