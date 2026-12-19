// Command crawler fetches go.mod files from a Go module proxy, computes MVS
// dependency graphs for seed modules and publishes the v1 data API (see
// docs/specs/data-schema-v1.md) to S3-compatible object storage, or to a local directory.
// See CLAUDE.md.
package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"syscall"
	"time"
)

const (
	defaultProxyURL = "https://proxy.golang.org"
	// 8 parallel requests is polite to proxy.golang.org and still finishes a 10-seed crawl in minutes.
	defaultConcurrency = 8
	defaultSeedsFile   = "seeds.txt"
	defaultCompareFile = "compare.txt"
	// Default local output when no S3 environment is configured; ignored by git.
	defaultOutDir = "out"
	// Sub-directories of -out: same layout as the two buckets.
	localDataDir = "data"
	localRawDir  = "raw"

	// Caps: the flag default comes from these variables, so CI can set them without editing the command.
	envMaxNewVersions = "CRAWLER_MAX_NEW_VERSIONS"
	envMaxDepth       = "CRAWLER_MAX_DEPTH"
	envMaxModules     = "CRAWLER_MAX_MODULES"

	// Purge and warm-up lists for the CDN job, and the public API base URL they use.
	envPurgeList = "CRAWLER_PURGE_LIST"
	envWarmList  = "CRAWLER_WARM_LIST"
	envAPIURL    = "CRAWLER_API_URL"

	// S3-compatible storage; the first five are required to select it.
	envEndpoint     = "S3_ENDPOINT"
	envAccessKeyID  = "S3_ACCESS_KEY_ID"
	envSecretKey    = "S3_SECRET_ACCESS_KEY"
	envDataBucket   = "S3_DATA_BUCKET"
	envRawBucket    = "S3_RAW_BUCKET"
	envRegion       = "S3_REGION"           // optional
	envPathStyle    = "S3_FORCE_PATH_STYLE" // optional bool, default false
	envChecksumMode = "S3_CHECKSUM_MODE"    // optional: when_required (default) | when_supported
)

func main() {
	if err := run(os.Args[1:], os.Getenv); err != nil {
		slog.Error("crawl failed", "err", err)
		os.Exit(1)
	}
}

// openStores picks the local directory when -out is given or no required S3 variable is set,
// else the two S3 buckets. A partial S3 configuration is an error: it would silently write to disk.
func openStores(out string, getenv func(string) string) (data, raw Store, kind string, err error) {
	required := []string{envEndpoint, envAccessKeyID, envSecretKey, envDataBucket, envRawBucket}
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
		return nil, nil, "", fmt.Errorf("%w: incomplete S3 configuration, missing: %v", errUsage, missing)
	}
	if out != "" || set == 0 {
		if out == "" {
			out = defaultOutDir
		}
		return NewLocalStore(filepath.Join(out, localDataDir)), NewLocalStore(filepath.Join(out, localRawDir)), "local", nil
	}
	pathStyle := false
	if v := getenv(envPathStyle); v != "" {
		b, perr := strconv.ParseBool(v)
		if perr != nil {
			return nil, nil, "", fmt.Errorf("%w: %s must be a boolean", errUsage, envPathStyle)
		}
		pathStyle = b
	}
	base := S3Config{
		Endpoint: getenv(envEndpoint), Region: getenv(envRegion), AccessKeyID: getenv(envAccessKeyID), SecretAccessKey: getenv(envSecretKey),
		ForcePathStyle: pathStyle, ChecksumMode: getenv(envChecksumMode),
	}
	dataCfg, rawCfg := base, base
	dataCfg.Bucket, rawCfg.Bucket = getenv(envDataBucket), getenv(envRawBucket)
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

// envInt reads a non-negative integer cap from the environment; unset means 0 (unlimited).
// An invalid value is recorded in *bad: silently running uncapped would defeat the cap.
func envInt(getenv func(string) string, name string, bad *error) int {
	v := getenv(name)
	if v == "" {
		return 0
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < 0 {
		*bad = fmt.Errorf("%w: %s must be a non-negative integer", errUsage, name)
		return 0
	}
	return n
}

func run(args []string, getenv func(string) string) error {
	var badEnv error
	fs := flag.NewFlagSet("crawler", flag.ContinueOnError)
	seeds := fs.String("seeds", defaultSeedsFile, "seeds file, one module path per line")
	out := fs.String("out", "", "local output directory (default when no S3 env is set: ./"+defaultOutDir+")")
	compare := fs.String("compare", defaultCompareFile, "curated comparison pairs file (empty = none)")
	proxyURL := fs.String("proxy", defaultProxyURL, "GOPROXY base URL")
	osvURL := fs.String("osv", defaultOSVURL, "OSV API base URL")
	concurrency := fs.Int("concurrency", defaultConcurrency, "parallel HTTP requests")
	maxNew := fs.Int("max-new-versions", envInt(getenv, envMaxNewVersions, &badEnv), "stop after this many new per-version files (0 = unlimited; env "+envMaxNewVersions+")")
	maxDepth := fs.Int("max-depth", envInt(getenv, envMaxDepth, &badEnv), "deepest module level computed, seeds are 0 (0 = unlimited; env "+envMaxDepth+")")
	maxModules := fs.Int("max-modules", envInt(getenv, envMaxModules, &badEnv), "modules computed per run (0 = unlimited; env "+envMaxModules+")")
	skipOSV := fs.Bool("skip-osv", false, "do not refresh advisories.json")
	siteURL := fs.String("site-url", defaultSiteURL, "base URL of the SSR site, used in sitemaps and the purge and warm lists")
	apiURL := fs.String("api-url", cmp.Or(getenv(envAPIURL), defaultAPIURL), "public base URL of the data API, used in the purge list (env "+envAPIURL+")")
	purgeList := fs.String("purge-list", getenv(envPurgeList), "write the URLs whose content changed this run, one per line, for a CDN purge (env "+envPurgeList+")")
	warmList := fs.String("warm-list", getenv(envWarmList), "write the URLs of new version pages, one per line, for a CDN warm-up (env "+envWarmList+")")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if badEnv != nil {
		return badEnv
	}
	if *concurrency < 1 {
		return fmt.Errorf("%w: -concurrency must be >= 1", errUsage)
	}
	for name, v := range map[string]int{"-max-new-versions": *maxNew, "-max-depth": *maxDepth, "-max-modules": *maxModules} {
		if v < 0 {
			return fmt.Errorf("%w: %s must be >= 0 (0 = unlimited)", errUsage, name)
		}
	}

	data, raw, kind, err := openStores(*out, getenv)
	if err != nil {
		return err
	}
	slog.Info("stores opened", "kind", kind)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg := Config{SeedsFile: *seeds, CompareFile: *compare, Concurrency: *concurrency, MaxNewVersions: *maxNew, MaxDepth: *maxDepth, MaxModules: *maxModules, SkipOSV: *skipOSV, SiteURL: *siteURL, APIURL: *apiURL, PurgeList: *purgeList, WarmList: *warmList}
	c := NewCrawler(cfg, data, raw, NewProxy(*proxyURL, HTTPOptions{}), NewOSV(*osvURL, HTTPOptions{}), time.Now)

	start := time.Now()
	st, err := c.Run(ctx)
	slog.Info("crawl finished",
		"duration", time.Since(start).Round(time.Second),
		"seeds", st.Seeds,
		"modules_failed", st.SeedsFailed.Load(),
		"modules_total", st.ModulesTotal,
		"modules_computed", st.ModulesComputed,
		"modules_deferred", st.ModulesDeferred,
		"cap_hit", st.CapHit,
		"modules_per_depth", fmt.Sprint(st.PerDepth),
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
