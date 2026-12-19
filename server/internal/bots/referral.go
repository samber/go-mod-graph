package bots

import (
	"net/url"
	"strings"
)

// Source is the referral source label. The set is fixed, so cardinality is bounded.
type Source string

// Referral sources.
const (
	SourceChatGPT    Source = "chatgpt"
	SourcePerplexity Source = "perplexity"
	SourceClaude     Source = "claude"
	SourceGemini     Source = "gemini"
	SourceCopilot    Source = "copilot"
	SourceGoogle     Source = "google"
	SourceBing       Source = "bing"
	SourceDuckDuckGo Source = "duckduckgo"
	SourceGitHub     Source = "github"
	SourceOther      Source = "other"
	SourceNone       Source = "none"
)

// Sources lists every Source, for metric pre-registration and tests.
var Sources = []Source{
	SourceChatGPT, SourcePerplexity, SourceClaude, SourceGemini, SourceCopilot, SourceGoogle,
	SourceBing, SourceDuckDuckGo, SourceGitHub, SourceOther, SourceNone,
}

// exactHosts maps a host (or any subdomain of it) to a source. They are checked before the Google
// country-domain rule so gemini.google.com is not counted as Google search.
var exactHosts = []struct {
	domain string
	source Source
}{
	{"gemini.google.com", SourceGemini},
	{"chatgpt.com", SourceChatGPT},
	{"chat.openai.com", SourceChatGPT},
	{"perplexity.ai", SourcePerplexity},
	{"claude.ai", SourceClaude},
	{"copilot.microsoft.com", SourceCopilot},
	{"bing.com", SourceBing},
	{"duckduckgo.com", SourceDuckDuckGo},
	{"github.com", SourceGitHub},
}

// ReferralSource maps a Referer header value to a Source. Only the host is read; the path and
// query of the Referer are discarded.
func ReferralSource(referer string) Source {
	if strings.TrimSpace(referer) == "" {
		return SourceNone
	}
	u, err := url.Parse(referer)
	if err != nil || u.Hostname() == "" {
		return SourceOther
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))

	for _, h := range exactHosts {
		if host == h.domain || strings.HasSuffix(host, "."+h.domain) {
			return h.source
		}
	}
	if isGoogleHost(host) {
		return SourceGoogle
	}
	return SourceOther
}

// isGoogleHost matches google.<tld> and google.<co|com>.<cc> under any subdomain (www.google.fr,
// google.co.uk, www.google.com.br).
func isGoogleHost(host string) bool {
	labels := strings.Split(host, ".")
	n := len(labels)
	switch {
	case n >= 2 && labels[n-2] == "google":
		return true
	case n >= 3 && labels[n-3] == "google" && (labels[n-2] == "co" || labels[n-2] == "com"):
		return true
	}
	return false
}
