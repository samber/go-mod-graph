package bots

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	uaChrome = "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36"
	uaSafari = "Mozilla/5.0 (iPhone; CPU iPhone OS 17_5 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/17.5 Mobile/15E148 Safari/604.1"
	uaFirefx = "Mozilla/5.0 (X11; Linux x86_64; rv:133.0) Gecko/20100101 Firefox/133.0"
)

func newClassifier(t *testing.T) *Classifier {
	t.Helper()
	c, err := New(nil)
	require.NoError(t, err)
	return c
}

func request(ua string, headers map[string]string) *http.Request {
	r := httptest.NewRequest(http.MethodGet, "/", http.NoBody)
	if ua != "" {
		r.Header.Set("User-Agent", ua)
	}
	for k, v := range headers {
		r.Header.Set(k, v)
	}
	return r
}

func TestClassifyUserAgents(t *testing.T) {
	tests := []struct {
		name        string
		ua          string
		wantClass   Class
		wantCrawler string
	}{
		{"Googlebot", "Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)", ClassSearchEngine, "googlebot"},
		{"Googlebot smartphone", "Mozilla/5.0 (Linux; Android 6.0.1; Nexus 5X Build/MMB29P) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Mobile Safari/537.36 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)", ClassSearchEngine, "googlebot"},
		{"Bingbot", "Mozilla/5.0 AppleWebKit/537.36 (KHTML, like Gecko; compatible; bingbot/2.0; +http://www.bing.com/bingbot.htm) Chrome/116.0.1938.76 Safari/537.36", ClassSearchEngine, "bingbot"},
		{"YandexBot", "Mozilla/5.0 (compatible; YandexBot/3.0; +http://yandex.com/bots)", ClassSearchEngine, "yandexbot"},
		{"DuckDuckBot", "DuckDuckBot/1.1; (+http://duckduckgo.com/duckduckbot.html)", ClassSearchEngine, "duckduckbot"},
		{"Applebot", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_5) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/13.1.1 Safari/605.1.15 (Applebot/0.1; +http://www.apple.com/go/applebot)", ClassSearchEngine, "applebot"},
		{"Applebot-Extended", "Mozilla/5.0 (compatible; Applebot-Extended/0.1; +http://www.apple.com/go/applebot)", ClassAITraining, "applebot-extended"},
		{"GPTBot", "Mozilla/5.0 AppleWebKit/537.36 (KHTML, like Gecko); compatible; GPTBot/1.2; +https://openai.com/gptbot", ClassAITraining, "gptbot"},
		{"OAI-SearchBot", "Mozilla/5.0 AppleWebKit/537.36 (KHTML, like Gecko); compatible; OAI-SearchBot/1.0; +https://openai.com/searchbot", ClassAISearch, "oai-searchbot"},
		{"ChatGPT-User", "Mozilla/5.0 AppleWebKit/537.36 (KHTML, like Gecko); compatible; ChatGPT-User/1.0; +https://openai.com/bot", ClassAIAssistant, "chatgpt-user"},
		{"ClaudeBot", "Mozilla/5.0 AppleWebKit/537.36 (KHTML, like Gecko; compatible; ClaudeBot/1.0; +claudebot@anthropic.com)", ClassAITraining, "claudebot"},
		{"Claude-SearchBot", "Mozilla/5.0 AppleWebKit/537.36 (KHTML, like Gecko; compatible; Claude-SearchBot/1.0; +Claude-SearchBot@anthropic.com)", ClassAISearch, "claude-searchbot"},
		{"Claude-User", "Mozilla/5.0 AppleWebKit/537.36 (KHTML, like Gecko; compatible; Claude-User/1.0; +Claude-User@anthropic.com)", ClassAIAssistant, "claude-user"},
		{"PerplexityBot", "Mozilla/5.0 AppleWebKit/537.36 (KHTML, like Gecko; compatible; PerplexityBot/1.0; +https://perplexity.ai/perplexitybot)", ClassAISearch, "perplexitybot"},
		{"Perplexity-User", "Mozilla/5.0 AppleWebKit/537.36 (KHTML, like Gecko; compatible; Perplexity-User/1.0; +https://perplexity.ai/perplexity-user)", ClassAIAssistant, "perplexity-user"},
		{"CCBot", "CCBot/2.0 (https://commoncrawl.org/faq/)", ClassAITraining, "ccbot"},
		{"Bytespider", "Mozilla/5.0 (Linux; Android 5.0) AppleWebKit/537.36 (KHTML, like Gecko) Mobile Safari/537.36 (compatible; Bytespider; spider-feedback@bytedance.com)", ClassAITraining, "bytespider"},
		{"meta-externalagent", "meta-externalagent/1.1 (+https://developers.facebook.com/docs/sharing/webmasters/crawler)", ClassAITraining, "meta-externalagent"},
		{"AhrefsBot", "Mozilla/5.0 (compatible; AhrefsBot/7.0; +http://ahrefs.com/robot/)", ClassSEOTool, "ahrefsbot"},
		{"SemrushBot", "Mozilla/5.0 (compatible; SemrushBot/7~bl; +http://www.semrush.com/bot.html)", ClassSEOTool, "semrushbot"},
		{"MJ12bot", "Mozilla/5.0 (compatible; MJ12bot/v1.4.8; http://mj12bot.com/)", ClassSEOTool, "mj12bot"},
		{"Slackbot", "Slackbot-LinkExpanding 1.0 (+https://api.slack.com/robots)", ClassSocialPreview, "slackbot"},
		{"Twitterbot", "Twitterbot/1.0", ClassSocialPreview, "twitterbot"},
		{"facebookexternalhit", "facebookexternalhit/1.1 (+http://www.facebook.com/externalhit_uatext.php)", ClassSocialPreview, "facebookexternalhit"},
		{"LinkedInBot", "LinkedInBot/1.0 (compatible; Mozilla/5.0; Apache-HttpClient +http://www.linkedin.com)", ClassSocialPreview, "linkedinbot"},
		{"Discordbot", "Mozilla/5.0 (compatible; Discordbot/2.0; +https://discordapp.com)", ClassSocialPreview, "discordbot"},
		{"UptimeRobot", "Mozilla/5.0 (compatible; UptimeRobot/2.0; http://www.uptimerobot.com/)", ClassMonitoring, "uptimerobot"},
		{"Better Stack", "Better Stack Better Uptime Bot Mozilla/5.0", ClassMonitoring, "betterstack"},
		{"curl is a generic bot", "curl/8.7.1", ClassOtherBot, CrawlerOther},
		{"python-requests is a generic bot", "python-requests/2.32.3", ClassOtherBot, CrawlerOther},
		{"Go http client is a generic bot", "Go-http-client/2.0", ClassOtherBot, CrawlerOther},
		{"empty user agent is a bot", "", ClassOtherBot, CrawlerOther},
		{"blank user agent is a bot", "   ", ClassOtherBot, CrawlerOther},
		{"uppercase token still matches", "MOZILLA/5.0 GOOGLEBOT/2.1", ClassSearchEngine, "googlebot"},
		{"Chrome", uaChrome, ClassHuman, CrawlerNone},
		{"Safari iOS", uaSafari, ClassHuman, CrawlerNone},
		{"Firefox", uaFirefx, ClassHuman, CrawlerNone},
	}
	c := newClassifier(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// The empty case must reach the classifier without a User-Agent header at all.
			got := c.Classify(request(tt.ua, nil))
			assert.Equal(t, tt.wantClass, got.Class)
			assert.Equal(t, tt.wantCrawler, got.Crawler)
			assert.Equal(t, VerifiedUnknown, got.Verified, "no Cloudflare headers, no verification signal")
		})
	}
}

func TestEveryEmittedCrawlerIsInTheBoundedSet(t *testing.T) {
	bounded := map[string]bool{}
	for _, name := range Crawlers() {
		bounded[name] = true
	}
	for _, r := range curatedRules() {
		assert.True(t, bounded[r.crawler], r.crawler)
	}
	assert.LessOrEqual(t, len(Crawlers()), 70, "crawler label is a cardinality budget: keep the allowlist short")
}

func TestCuratedTokensAreLowercaseAndOrderedSafely(t *testing.T) {
	rules := curatedRules()
	for i, r := range rules {
		assert.Equal(t, strings.ToLower(r.token), r.token, "tokens are matched against a lowercased UA")
		for _, later := range rules[i+1:] {
			// An earlier rule whose token is contained in a later token would shadow it.
			assert.False(t, strings.Contains(later.token, r.token) && later.token != r.token,
				"rule %q shadows later rule %q", r.token, later.token)
		}
	}
}

func TestClassifyCloudflareSignals(t *testing.T) {
	googlebotUA := "Mozilla/5.0 (compatible; Googlebot/2.1; +http://www.google.com/bot.html)"
	tests := []struct {
		name         string
		ua           string
		headers      map[string]string
		wantClass    Class
		wantCrawler  string
		wantVerified Verified
	}{
		{"verified header true", googlebotUA, map[string]string{"X-CF-Verified": "true", "X-CF-Bot-Category": "Search Engine Crawler"}, ClassSearchEngine, "googlebot", VerifiedTrue},
		{"verified flag only", googlebotUA, map[string]string{"X-CF-Verified": "true"}, ClassSearchEngine, "googlebot", VerifiedTrue},
		{"category only", googlebotUA, map[string]string{"X-CF-Bot-Category": "Search Engine Crawler"}, ClassSearchEngine, "googlebot", VerifiedTrue},
		{"spoofed Googlebot", googlebotUA, map[string]string{"X-CF-Verified": "false"}, ClassSearchEngine, "googlebot", VerifiedFalse},
		{"spoofed flag is case insensitive", googlebotUA, map[string]string{"X-CF-Verified": " FALSE "}, ClassSearchEngine, "googlebot", VerifiedFalse},
		{"no headers", googlebotUA, nil, ClassSearchEngine, "googlebot", VerifiedUnknown},
		{"garbage header value", googlebotUA, map[string]string{"X-CF-Verified": "maybe"}, ClassSearchEngine, "googlebot", VerifiedUnknown},
		{"generic bot with false flag is not called spoofed", "curl/8.7.1", map[string]string{"X-CF-Verified": "false"}, ClassOtherBot, CrawlerOther, VerifiedUnknown},
		{"browser UA with false flag stays human", uaChrome, map[string]string{"X-CF-Verified": "false"}, ClassHuman, CrawlerNone, VerifiedUnknown},
		{"browser UA with true flag stays human until a category says otherwise", uaChrome, map[string]string{"X-CF-Verified": "true"}, ClassHuman, CrawlerNone, VerifiedUnknown},
		{"Cloudflare category overrides a browser-like UA", uaChrome, map[string]string{"X-CF-Verified": "true", "X-CF-Bot-Category": "AI Assistant"}, ClassAIAssistant, CrawlerOther, VerifiedTrue},
		{"Cloudflare AI Crawler category", "curl/8.7.1", map[string]string{"X-CF-Bot-Category": "AI Crawler"}, ClassAITraining, CrawlerOther, VerifiedTrue},
		{"Cloudflare AI Search category", "curl/8.7.1", map[string]string{"X-CF-Bot-Category": "ai search"}, ClassAISearch, CrawlerOther, VerifiedTrue},
		{"Cloudflare new Search category", "curl/8.7.1", map[string]string{"X-CF-Bot-Category": "Search"}, ClassSearchEngine, CrawlerOther, VerifiedTrue},
		{"unknown Cloudflare category keeps UA class", googlebotUA, map[string]string{"X-CF-Bot-Category": "Brand New Category"}, ClassSearchEngine, "googlebot", VerifiedTrue},
		{"Cloudflare category wins over the UA class", "Mozilla/5.0 GPTBot/1.2", map[string]string{"X-CF-Bot-Category": "AI Search"}, ClassAISearch, "gptbot", VerifiedTrue},
		{"empty category with false flag on a browser UA", uaChrome, map[string]string{"X-CF-Verified": "false", "X-CF-Bot-Category": ""}, ClassHuman, CrawlerNone, VerifiedUnknown},
	}
	c := newClassifier(t)
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := c.Classify(request(tt.ua, tt.headers))
			assert.Equal(t, Result{Class: tt.wantClass, Crawler: tt.wantCrawler, Verified: tt.wantVerified}, got)
		})
	}
}

type fixedVerifier Verified

func (f fixedVerifier) Verify(*http.Request, Class, string) Verified { return Verified(f) }

func TestCustomVerifierIsUsedForBotsOnly(t *testing.T) {
	c, err := New(fixedVerifier(VerifiedFalse))
	require.NoError(t, err)

	assert.Equal(t, VerifiedFalse, c.Classify(request("curl/8", nil)).Verified)
	assert.Equal(t, VerifiedUnknown, c.Classify(request(uaChrome, nil)).Verified, "humans are never verified or spoofed")
}

func TestOversizedUserAgentIsBounded(t *testing.T) {
	c := newClassifier(t)
	long := uaChrome + strings.Repeat(" padding", 5000)
	assert.Equal(t, ClassHuman, c.Classify(request(long, nil)).Class)

	// A bot token hidden past the cap is not honoured: bounded work wins over completeness.
	hidden := strings.Repeat("x", maxUserAgentLen) + " Googlebot/2.1"
	assert.Equal(t, ClassHuman, c.Classify(request(hidden, nil)).Class)
}

func TestGenericCacheStaysBounded(t *testing.T) {
	const capacity = 8
	c := newClassifier(t)
	c.generic.maxCache = capacity
	for i := range capacity * 3 {
		c.Classify(request("Mozilla/5.0 random-"+strconv.Itoa(i), nil))
	}
	c.generic.mu.Lock()
	defer c.generic.mu.Unlock()
	assert.LessOrEqual(t, len(c.generic.cache), capacity)
	assert.NotEmpty(t, c.generic.cache)
}

func TestSnapshotLoads(t *testing.T) {
	g, err := newGenericMatcher()
	require.NoError(t, err)
	assert.True(t, g.matches("curl/8.7.1"))
	assert.False(t, g.matches(uaChrome))
	assert.Equal(t, "2026-12-19", SnapshotDate)
}

func BenchmarkClassifyHuman(b *testing.B) {
	c, err := New(nil)
	require.NoError(b, err)
	b.ReportAllocs()
	for i := 0; b.Loop(); i++ {
		// Distinct UAs defeat the memo: this is the worst case.
		c.classifyUA(uaChrome + strings.Repeat("x", i%maxUserAgentLen/2))
	}
}

func TestReferralSource(t *testing.T) {
	tests := []struct {
		referer string
		want    Source
	}{
		{"", SourceNone},
		{"   ", SourceNone},
		{"https://chatgpt.com/", SourceChatGPT},
		{"https://chatgpt.com/c/abc?x=1", SourceChatGPT},
		{"https://chat.openai.com/", SourceChatGPT},
		{"https://www.perplexity.ai/search/xyz", SourcePerplexity},
		{"https://perplexity.ai/", SourcePerplexity},
		{"https://claude.ai/chat/123", SourceClaude},
		{"https://gemini.google.com/app", SourceGemini},
		{"https://copilot.microsoft.com/", SourceCopilot},
		{"https://www.google.com/", SourceGoogle},
		{"https://www.google.fr/search?q=x", SourceGoogle},
		{"https://google.co.uk/", SourceGoogle},
		{"https://www.google.com.br/", SourceGoogle},
		{"https://www.bing.com/search?q=x", SourceBing},
		{"https://duckduckgo.com/", SourceDuckDuckGo},
		{"https://html.duckduckgo.com/html", SourceDuckDuckGo},
		{"https://github.com/samber/lo", SourceGitHub},
		{"https://gist.github.com/x", SourceGitHub},
		{"https://news.ycombinator.com/item?id=1", SourceOther},
		{"https://example.com/", SourceOther},
		{"android-app://com.google.android.googlequicksearchbox", SourceOther},
		{"not a url", SourceOther},
		{"://", SourceOther},
		{"https://CHATGPT.COM/", SourceChatGPT},
		{"https://chatgpt.com./", SourceChatGPT},
		// Lookalike hosts must not be credited to the real source.
		{"https://evilchatgpt.com/", SourceOther},
		{"https://chatgpt.com.evil.example/", SourceOther},
		{"https://notgithub.com/", SourceOther},
		{"https://google.evil.example/", SourceOther},
		{"https://example.com/?next=https://chatgpt.com/", SourceOther},
	}
	for _, tt := range tests {
		t.Run(tt.referer, func(t *testing.T) {
			assert.Equal(t, tt.want, ReferralSource(tt.referer))
		})
	}
}

func TestSourcesAreCovered(t *testing.T) {
	seen := map[Source]bool{}
	for _, s := range Sources {
		seen[s] = true
	}
	for _, s := range []Source{SourceChatGPT, SourcePerplexity, SourceClaude, SourceGemini, SourceCopilot, SourceGoogle, SourceBing, SourceDuckDuckGo, SourceGitHub, SourceOther, SourceNone} {
		assert.True(t, seen[s], s)
	}
	assert.Len(t, Sources, 11)
}
