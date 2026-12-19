// Package bots classifies requests into the fixed traffic classes used by metrics and logs.
//
// Classification order:
//  1. A curated table of ~50 named crawlers gives class and crawler name (rules.go).
//  2. The embedded crawler-user-agents list (github.com/monperrus/crawler-user-agents)
//     flags any other known bot as other_bot.
//  3. Everything else is human.
//
// A Verifier then decides the "verified" label. The default HeaderVerifier trusts the headers a
// Cloudflare Request Header Transform Rule adds (X-CF-Bot-Category, X-CF-Verified); Cloudflare
// computes them from IP ranges and Web Bot Auth, so a visitor cannot forge them through Cloudflare.
//
// IP-range verification (Googlebot, Bingbot, GPTBot, Anthropic ranges) is not implemented: a future
// verifier implements Verifier, reads the client address transiently, and stores nothing.
package bots

import (
	"net/http"
	"strings"
)

// Class is the traffic class label. The set is fixed, so label cardinality is bounded.
type Class string

// Traffic classes.
const (
	ClassSearchEngine  Class = "search_engine"
	ClassAISearch      Class = "ai_search"
	ClassAIAssistant   Class = "ai_assistant"
	ClassAITraining    Class = "ai_training"
	ClassSEOTool       Class = "seo_tool"
	ClassSocialPreview Class = "social_preview"
	ClassMonitoring    Class = "monitoring"
	ClassOtherBot      Class = "other_bot"
	ClassHuman         Class = "human"
)

// Classes lists every Class, for metric pre-registration and tests.
var Classes = []Class{
	ClassSearchEngine, ClassAISearch, ClassAIAssistant, ClassAITraining, ClassSEOTool,
	ClassSocialPreview, ClassMonitoring, ClassOtherBot, ClassHuman,
}

// Verified is the "verified" label.
type Verified string

// Verification outcomes.
const (
	// VerifiedTrue: the edge confirmed the bot identity.
	VerifiedTrue Verified = "true"
	// VerifiedFalse: the user agent claims a verifiable bot but the edge disagrees (spoofed).
	VerifiedFalse Verified = "false"
	// VerifiedUnknown: no signal.
	VerifiedUnknown Verified = "unknown"
)

const (
	// CrawlerOther is the crawler label for bots outside the allowlist.
	CrawlerOther = "other"
	// CrawlerNone is the crawler label for humans.
	CrawlerNone = "none"

	// maxUserAgentLen bounds the work done per request: real bot UAs are under 300 bytes.
	maxUserAgentLen = 512
)

// Result is the classification of one request.
type Result struct {
	Class Class
	// Crawler is a name from the allowlist, CrawlerOther, or CrawlerNone for humans.
	Crawler  string
	Verified Verified
}

// Verifier decides whether a bot identity claimed by the user agent is confirmed.
type Verifier interface {
	// Verify is called only for requests classified as a bot. crawler is the allowlist name.
	Verify(r *http.Request, class Class, crawler string) Verified
}

// Classifier classifies requests. It is safe for concurrent use.
type Classifier struct {
	named    []namedRule
	generic  *genericMatcher
	verifier Verifier
}

// New builds a Classifier. A nil verifier selects HeaderVerifier.
func New(verifier Verifier) (*Classifier, error) {
	generic, err := newGenericMatcher()
	if err != nil {
		return nil, err
	}
	if verifier == nil {
		verifier = HeaderVerifier{}
	}
	return &Classifier{named: curatedRules(), generic: generic, verifier: verifier}, nil
}

// Classify returns the class, crawler name and verification of r.
func (c *Classifier) Classify(r *http.Request) Result {
	class, crawler := c.classifyUA(r.UserAgent())

	// A category verified by Cloudflare is not spoofable: it wins over the user agent.
	if cfClass, ok := cloudflareClass(r); ok && cloudflareVerified(r) {
		class = cfClass
		if crawler == CrawlerNone {
			crawler = CrawlerOther
		}
	}

	if class == ClassHuman {
		return Result{Class: ClassHuman, Crawler: CrawlerNone, Verified: VerifiedUnknown}
	}
	return Result{Class: class, Crawler: crawler, Verified: c.verifier.Verify(r, class, crawler)}
}

func (c *Classifier) classifyUA(ua string) (Class, string) {
	if len(ua) > maxUserAgentLen {
		ua = ua[:maxUserAgentLen]
	}
	lower := strings.ToLower(ua)
	for _, rule := range c.named {
		if strings.Contains(lower, rule.token) {
			return rule.class, rule.crawler
		}
	}
	if strings.TrimSpace(ua) == "" || c.generic.matches(ua) {
		return ClassOtherBot, CrawlerOther
	}
	return ClassHuman, CrawlerNone
}
