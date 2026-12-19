package bots

import (
	"net/http"
	"strings"
)

// Request headers set by a Cloudflare Request Header Transform Rule (see spec §11):
//
//	X-CF-Bot-Category = cf.verified_bot_category
//	X-CF-Verified     = cf.client.bot
const (
	HeaderBotCategory = "X-CF-Bot-Category"
	HeaderVerified    = "X-CF-Verified"
)

// HeaderVerifier derives "verified" from the Cloudflare headers.
//
//   - X-CF-Verified true, or a non-empty X-CF-Bot-Category: verified bot.
//   - X-CF-Verified false and the user agent claims a named bot class: spoofed.
//   - otherwise unknown (headers absent, or the user agent claims nothing verifiable).
type HeaderVerifier struct{}

// Verify implements Verifier.
func (HeaderVerifier) Verify(r *http.Request, class Class, _ string) Verified {
	if class == ClassHuman {
		return VerifiedUnknown
	}
	if cloudflareVerified(r) {
		return VerifiedTrue
	}
	if isFalse(r.Header.Get(HeaderVerified)) && class != ClassOtherBot {
		return VerifiedFalse
	}
	return VerifiedUnknown
}

// cloudflareVerified is true when the edge vouches for the bot identity. Cloudflare only sets a
// category on verified bots, so a non-empty category counts too.
func cloudflareVerified(r *http.Request) bool {
	return isTrue(r.Header.Get(HeaderVerified)) || strings.TrimSpace(r.Header.Get(HeaderBotCategory)) != ""
}

func isTrue(v string) bool  { return strings.EqualFold(strings.TrimSpace(v), "true") }
func isFalse(v string) bool { return strings.EqualFold(strings.TrimSpace(v), "false") }

// cloudflareClasses maps Cloudflare verified bot categories to our classes. The taxonomy changed
// on 2026-07-01 (search crawlers moved to "Search"); both spellings are accepted. Unknown
// categories are ignored rather than guessed.
var cloudflareClasses = map[string]Class{
	"search engine crawler": ClassSearchEngine,
	"search":                ClassSearchEngine,
	"ai crawler":            ClassAITraining,
	"ai assistant":          ClassAIAssistant,
	"ai search":             ClassAISearch,
}

func cloudflareClass(r *http.Request) (Class, bool) {
	c, ok := cloudflareClasses[strings.ToLower(strings.TrimSpace(r.Header.Get(HeaderBotCategory)))]
	return c, ok
}
