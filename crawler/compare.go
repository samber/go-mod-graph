package main

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"os"
	"sort"
	"strings"

	"golang.org/x/mod/module"
)

const compareKey = dataPrefix + "compare.json"

// LoadCompare reads curated comparison pairs, one "moduleA moduleB" per line ('#' starts a comment).
func LoadCompare(path string) ([][2]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var pairs [][2]string
	sc := bufio.NewScanner(bytes.NewReader(data))
	for n := 1; sc.Scan(); n++ {
		line, _, _ := strings.Cut(sc.Text(), "#")
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if len(fields) != 2 {
			return nil, fmt.Errorf("%s:%d: want two module paths, got %d fields", path, n, len(fields))
		}
		for _, f := range fields {
			if err := module.CheckPath(f); err != nil {
				return nil, fmt.Errorf("%s:%d: invalid module path %q: %w", path, n, f, err)
			}
		}
		pairs = append(pairs, [2]string{fields[0], fields[1]})
	}
	return pairs, sc.Err()
}

// buildCompare keeps the pairs whose two modules are computed, each ordered A < B,
// deduplicated and sorted. A dropped pair is logged.
func buildCompare(pairs [][2]string, computed func(string) bool) CompareDoc {
	doc := CompareDoc{Envelope: newEnvelope(), Pairs: [][2]string{}}
	seen := map[[2]string]bool{}
	for _, p := range pairs {
		a, b := p[0], p[1]
		if a > b {
			a, b = b, a
		}
		if a == b {
			slog.Warn("compare pair dropped: same module twice", "module", a)
			continue
		}
		if !computed(a) || !computed(b) {
			slog.Warn("compare pair dropped: a module is not computed", "a", a, "b", b)
			continue
		}
		if k := [2]string{a, b}; !seen[k] {
			seen[k] = true
			doc.Pairs = append(doc.Pairs, k)
		}
	}
	sort.Slice(doc.Pairs, func(i, j int) bool {
		if doc.Pairs[i][0] != doc.Pairs[j][0] {
			return doc.Pairs[i][0] < doc.Pairs[j][0]
		}
		return doc.Pairs[i][1] < doc.Pairs[j][1]
	})
	return doc
}

func (c *Crawler) publishCompare(ctx context.Context) {
	var pairs [][2]string
	if c.cfg.CompareFile != "" {
		var err error
		if pairs, err = LoadCompare(c.cfg.CompareFile); err != nil {
			c.fail(fmt.Errorf("load compare pairs: %w", err))
			return
		}
	}
	computed := func(m string) bool {
		s := c.mods[m]
		return s != nil && s.loaded && len(s.rows) > 0
	}
	doc := buildCompare(pairs, computed)
	c.changes.setPairs(doc.Pairs)
	c.putMutableKey(ctx, compareKey, doc)
}
