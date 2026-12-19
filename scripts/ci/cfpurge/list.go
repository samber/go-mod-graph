package main

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
)

// compareChangedMarker is the comment line the crawler writes when any compare page changed:
// one prefix purge on /compare/ replaces thousands of per-URL purges.
const compareChangedMarker = "# compare-changed"

// URLList is a parsed purge or warm list.
type URLList struct {
	URLs           []string // absolute URLs, deduplicated, input order kept
	CompareChanged bool     // the marker line was present
}

// ReadList parses one absolute URL per line. Blank lines and comments are ignored,
// except the compare-changed marker. A missing file is an empty list (the crawler
// may have failed before writing it; the workflow fails on the crawl status anyway).
func ReadList(path string) (URLList, error) {
	var out URLList
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return out, nil
	}
	if err != nil {
		return out, fmt.Errorf("open list: %w", err)
	}
	defer func() { _ = f.Close() }()

	seen := map[string]bool{}
	sc := bufio.NewScanner(f)
	// URLs are short, but a generous buffer avoids a silent truncation on odd input.
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		switch {
		case line == "":
		case line == compareChangedMarker:
			out.CompareChanged = true
		case strings.HasPrefix(line, "#"):
		case seen[line]:
		default:
			seen[line] = true
			out.URLs = append(out.URLs, line)
		}
	}
	if err := sc.Err(); err != nil {
		return out, fmt.Errorf("read list: %w", err)
	}
	return out, nil
}
