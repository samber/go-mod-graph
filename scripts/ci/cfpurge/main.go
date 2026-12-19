// Command cfpurge purges Cloudflare cache by URL and warms pages after a weekly crawl.
//
//	cfpurge purge -list purge.txt             (env CF_API_TOKEN, CF_ZONE_ID, SITE_URL)
//	cfpurge warm  -list purge.txt -list warm.txt
//
// Secrets come from the environment only, never from flags, so they stay out of process lists.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"time"
)

const (
	// DefaultSiteURL is the production site, used when SITE_URL is unset.
	DefaultSiteURL = "https://go-mod-graph.samber.dev"
	// warmClientTimeout is a backstop; each GET also has its own context timeout.
	warmClientTimeout = 60 * time.Second
)

type listFlag []string

func (l *listFlag) String() string     { return strings.Join(*l, ",") }
func (l *listFlag) Set(v string) error { *l = append(*l, v); return nil }

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Getenv, os.Stdout, os.Stderr, nil); err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		stop()
		os.Exit(1)
	}
}

// run is main without process globals. sleep is nil in production.
func run(ctx context.Context, args []string, getenv func(string) string, stdout, stderr io.Writer, sleep func(time.Duration)) error {
	if len(args) == 0 {
		return errors.New("usage: cfpurge purge|warm -list <file> [-list <file>...]")
	}
	cmd := args[0]
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.SetOutput(stderr)
	var lists listFlag
	fs.Var(&lists, "list", "URL list file (repeatable)")
	apiBase := fs.String("api-base", DefaultAPIBase, "Cloudflare API root (tests only)")
	rate := fs.Int("rate", WarmDefaultRate, "warm-up requests per second")
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	if cmd != "purge" && cmd != "warm" {
		return fmt.Errorf("unknown command %q", cmd)
	}
	if len(lists) == 0 {
		return errors.New("at least one -list is required")
	}
	var all URLList
	seen := map[string]bool{}
	for _, path := range lists {
		l, err := ReadList(path)
		if err != nil {
			return err
		}
		all.CompareChanged = all.CompareChanged || l.CompareChanged
		for _, u := range l.URLs {
			if !seen[u] {
				seen[u] = true
				all.URLs = append(all.URLs, u)
			}
		}
	}

	if cmd == "purge" {
		return runPurge(ctx, all, *apiBase, getenv, stdout, stderr, sleep)
	}
	res := Warm(ctx, &http.Client{Timeout: warmClientTimeout}, all.URLs, *rate, stderr)
	_, _ = fmt.Fprintf(stdout, "warm-up: %d urls, %d ok, %d not found (ignored), %d failed\n", len(all.URLs), res.OK, res.NotFound, res.Failed)
	if res.Failed > 0 {
		// Best effort: a failed warm-up costs one cold request later, not correctness.
		_, _ = fmt.Fprintf(stdout, "::warning::warm-up had %d failed requests\n", res.Failed)
	}
	return ctx.Err()
}

func runPurge(ctx context.Context, l URLList, apiBase string, getenv func(string) string, stdout, stderr io.Writer, sleep func(time.Duration)) error {
	prefix := ""
	if l.CompareChanged {
		siteURL := getenv("SITE_URL")
		if siteURL == "" {
			siteURL = DefaultSiteURL
		}
		u, err := url.Parse(siteURL)
		if err != nil || u.Host == "" {
			return errors.New("SITE_URL is not an absolute URL")
		}
		prefix = u.Host + ComparePrefixPath
	}
	if len(l.URLs) == 0 && prefix == "" {
		_, _ = fmt.Fprintln(stdout, "purge: nothing to purge, no API call")
		return nil
	}
	token, zone := getenv("CF_API_TOKEN"), getenv("CF_ZONE_ID")
	if token == "" || zone == "" {
		return errors.New("CF_API_TOKEN and CF_ZONE_ID must be set")
	}
	if sleep == nil {
		sleep = time.Sleep
	}
	p := &Purger{
		Client:      &http.Client{},
		APIBase:     apiBase,
		ZoneID:      zone,
		Token:       token,
		Sleep:       sleep,
		MaxAttempts: PurgeMaxAttempts,
		BaseBackoff: PurgeBaseBackoff,
		Log:         stderr,
	}
	res, err := p.Purge(ctx, l.URLs, prefix)
	_, _ = fmt.Fprintf(stdout, "purge: %d files in %d batches, %d prefixes\n", res.Files, res.Batches, res.Prefixes)
	return err
}
