// Command crawler fetches go.mod files from a Go module proxy, computes MVS
// dependency graphs for seed modules and publishes the v1 data API (see
// docs/specs/data-schema-v1.md) to Backblaze B2, or to a local directory.
// See CLAUDE.md.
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
	defaultSeedsFile   = "seeds.txt"
	// Default local output when no B2 environment is configured; ignored by git.
	defaultOutDir = "out"
	// Sub-directories of -out: same layout as the two buckets.
	localDataDir = "data"
	localRawDir  = "raw"

	envEndpoint  = "B2_S3_ENDPOINT"
	envRegion    = "B2_S3_REGION"
	envKeyID     = "B2_KEY_ID"
	envAppKey    = "B2_APP_KEY"
	envDataBkt   = "B2_DATA_BUCKET"
	envRawBucket = "B2_RAW_BUCKET"
)

func main() {
	if err := run(os.Args[1:], os.Getenv); err != nil {
		slog.Error("crawl failed", "err", err)
		os.Exit(1)
	}
}

// openStores picks the local directory when -out is given or no B2 variable is set,
// else the two S3 buckets. A partial B2 configuration is an error: it would silently write to disk.
func openStores(out string, getenv func(string) string) (data, raw Store, kind string, err error) {
	required := []string{envEndpoint, envKeyID, envAppKey, envDataBkt, envRawBucket}
	var missing []string
	set := 0
	for _, k := range required {
		if getenv(k) == "" {
			missing = append(missing, k)
		} else {
			set++
		}
	}
	if out == "" && set > 0 && len(missing) > 0 {
		return nil, nil, "", fmt.Errorf("%w: incomplete B2 configuration, missing: %v", errUsage, missing)
	}
	if out != "" || set == 0 {
		if out == "" {
			out = defaultOutDir
		}
		return NewLocalStore(filepath.Join(out, localDataDir)), NewLocalStore(filepath.Join(out, localRawDir)), "local", nil
	}
	base := S3Config{Endpoint: getenv(envEndpoint), Region: getenv(envRegion), KeyID: getenv(envKeyID), AppKey: getenv(envAppKey)}
	dataCfg, rawCfg := base, base
	dataCfg.Bucket, rawCfg.Bucket = getenv(envDataBkt), getenv(envRawBucket)
	d, err := NewS3Store(dataCfg)
	if err != nil {
		return nil, nil, "", err
	}
	r, err := NewS3Store(rawCfg)
	if err != nil {
		return nil, nil, "", err
	}
	return d, r, "s3", nil
}

func run(args []string, getenv func(string) string) error {
	fs := flag.NewFlagSet("crawler", flag.ContinueOnError)
	seeds := fs.String("seeds", defaultSeedsFile, "seeds file, one module path per line")
	out := fs.String("out", "", "local output directory (default when no B2 env is set: ./"+defaultOutDir+")")
	proxyURL := fs.String("proxy", defaultProxyURL, "GOPROXY base URL")
	osvURL := fs.String("osv", defaultOSVURL, "OSV API base URL")
	concurrency := fs.Int("concurrency", defaultConcurrency, "parallel HTTP requests")
	maxNew := fs.Int("max-new-versions", 0, "stop after this many new per-version files (0 = unlimited)")
	skipOSV := fs.Bool("skip-osv", false, "do not refresh advisories.json")
	siteURL := fs.String("site-url", defaultSiteURL, "base URL of the SSR site, used in sitemaps")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *concurrency < 1 {
		return fmt.Errorf("%w: -concurrency must be >= 1", errUsage)
	}
	if *maxNew < 0 {
		return fmt.Errorf("%w: -max-new-versions must be >= 0", errUsage)
	}

	data, raw, kind, err := openStores(*out, getenv)
	if err != nil {
		return err
	}
	slog.Info("stores opened", "kind", kind)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg := Config{SeedsFile: *seeds, Concurrency: *concurrency, MaxNewVersions: *maxNew, SkipOSV: *skipOSV, SiteURL: *siteURL}
	c := NewCrawler(cfg, data, raw, NewProxy(*proxyURL, HTTPOptions{}), NewOSV(*osvURL, HTTPOptions{}), time.Now)

	start := time.Now()
	st, err := c.Run(ctx)
	slog.Info("crawl finished",
		"duration", time.Since(start).Round(time.Second),
		"seeds", st.Seeds,
		"seeds_failed", st.SeedsFailed.Load(),
		"root_versions", st.RootVersions,
		"versions_existing", st.VersionsExisting,
		"versions_written", st.VersionsWritten.Load(),
		"versions_failed", st.VersionsFailed.Load(),
		"files_uploaded", st.FilesUploaded,
		"files_skipped_same_hash", st.FilesSkippedSame,
		"files_skipped_existing", st.FilesSkippedExist,
		"bytes_uploaded", st.BytesUploaded,
		"advisories_raw", st.AdvisoriesRaw,
		"advisories_deduped", st.AdvisoriesDeduped,
	)
	if errors.Is(err, context.Canceled) {
		return fmt.Errorf("interrupted: %w", err)
	}
	return err
}
