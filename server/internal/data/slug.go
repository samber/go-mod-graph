package data

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// CompareSeparator joins the two module slugs of a comparison URL (/compare/<a>-vs-<b>/).
const CompareSeparator = "-vs-"

var (
	majorSuffixRE = regexp.MustCompile(`^v\d+$`)
	slugRunRE     = regexp.MustCompile(`[^a-z0-9]+`)
)

// normalizeSlug collapses anything outside [a-z0-9] to single dashes so a slug is URL-safe.
func normalizeSlug(text string) string {
	return strings.Trim(slugRunRE.ReplaceAllString(strings.ToLower(text), "-"), "-")
}

// SlugCandidates lists the slugs one module could take, shortest and most readable first:
//
//	github.com/labstack/echo/v4 -> echo, echo-v4, labstack-echo, labstack-echo-v4, github-com-labstack-echo-v4
//
// It depends on the module path alone, so it is deterministic.
func SlugCandidates(modulePath string) []string {
	segments := strings.Split(modulePath, "/")
	last := segments[len(segments)-1]
	hasMajor := len(segments) > 1 && majorSuffixRE.MatchString(last)
	major := ""
	base := segments
	if hasMajor {
		major = last
		base = segments[:len(segments)-1]
	}
	name := base[len(base)-1]
	owner := ""
	if len(base) > 1 {
		owner = base[len(base)-2]
	}
	withMajor := func(s string) string {
		if major == "" {
			return s
		}
		return s + "-" + major
	}
	raw := []string{name, withMajor(name)}
	if owner != "" {
		raw = append(raw, owner+"-"+name, withMajor(owner+"-"+name))
	}
	raw = append(raw, modulePath)

	out := make([]string, 0, len(raw))
	for _, r := range raw {
		c := normalizeSlug(r)
		if c != "" && !slices.Contains(out, c) {
			out = append(out, c)
		}
	}
	return out
}

// BuildSlugs gives every module the shortest candidate no other module could also claim.
// The result is unique across the set, independent of input order, and a slug only changes when
// another module appears that shares one of its candidates. It fails when a module has no
// unclaimed candidate.
func BuildSlugs(modulePaths []string) (map[string]string, error) {
	candidates := make(map[string][]string, len(modulePaths))
	claims := map[string]int{}
	for _, p := range modulePaths {
		if _, dup := candidates[p]; dup {
			continue
		}
		c := SlugCandidates(p)
		candidates[p] = c
		for _, s := range c {
			claims[s]++
		}
	}
	slugs := make(map[string]string, len(candidates))
	for p, c := range candidates {
		i := slices.IndexFunc(c, func(s string) bool { return claims[s] == 1 })
		if i < 0 {
			return nil, fmt.Errorf("cannot derive a unique slug for %s: every candidate (%s) is shared", p, strings.Join(c, ", "))
		}
		slugs[p] = c[i]
	}
	return slugs, nil
}

// CompareSlug is the URL segment of a comparison page.
func CompareSlug(slugs map[string]string, a, b string) (string, error) {
	sa, okA := slugs[a]
	sb, okB := slugs[b]
	switch {
	case !okA:
		return "", fmt.Errorf("no slug for %s", a)
	case !okB:
		return "", fmt.Errorf("no slug for %s", b)
	}
	return sa + CompareSeparator + sb, nil
}
