package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestCanonicalIDs(t *testing.T) {
	vulns := map[string]*osvVuln{
		"GO-2024-0001":   {ID: "GO-2024-0001", Aliases: []string{"CVE-2024-1", "GHSA-aaaa"}},
		"GHSA-aaaa":      {ID: "GHSA-aaaa", Aliases: []string{"CVE-2024-1", "GO-2024-0001"}},
		"GHSA-only":      {ID: "GHSA-only", Aliases: []string{"CVE-2024-2"}},
		"GHSA-withdrawn": {ID: "GHSA-withdrawn", Withdrawn: "2024-02-01T00:00:00Z"},
		// Linked to GO-2024-0003 only through a shared CVE, and not by id.
		"GO-2024-0003": {ID: "GO-2024-0003", Aliases: []string{"CVE-2024-3"}},
		"GHSA-cve3":    {ID: "GHSA-cve3", Aliases: []string{"CVE-2024-3"}},
		// Two GO ids in one group: smallest wins.
		"GO-2024-0009": {ID: "GO-2024-0009", Aliases: []string{"CVE-2024-9"}},
		"GO-2024-0008": {ID: "GO-2024-0008", Aliases: []string{"CVE-2024-9"}},
		// GHSA-only group of two: smallest wins.
		"GHSA-b": {ID: "GHSA-b", Aliases: []string{"CVE-2024-5"}},
		"GHSA-a": {ID: "GHSA-a", Aliases: []string{"CVE-2024-5"}},
	}
	ids := []string{"GHSA-aaaa", "GO-2024-0001", "GHSA-only", "GHSA-withdrawn", "GHSA-cve3", "GO-2024-0003",
		"GO-2024-0009", "GO-2024-0008", "GHSA-b", "GHSA-a", "GO-2024-0001", "GHSA-unfetched"}
	got := canonicalIDs(ids, vulns)
	assert.Equal(t, map[string]string{
		"GO-2024-0001":   "GO-2024-0001",
		"GHSA-aaaa":      "GO-2024-0001",
		"GHSA-only":      "GHSA-only",
		"GO-2024-0003":   "GO-2024-0003",
		"GHSA-cve3":      "GO-2024-0003",
		"GO-2024-0009":   "GO-2024-0008",
		"GO-2024-0008":   "GO-2024-0008",
		"GHSA-a":         "GHSA-a",
		"GHSA-b":         "GHSA-a",
		"GHSA-unfetched": "GHSA-unfetched",
	}, got)
	assert.NotContains(t, got, "GHSA-withdrawn")
}

func TestCanonicalIDsEmpty(t *testing.T) {
	assert.Empty(t, canonicalIDs(nil, nil))
}
