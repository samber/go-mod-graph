package bots

type namedRule struct {
	// token is matched as a lowercase substring of the lowercase user agent.
	token   string
	crawler string
	class   Class
}

// curatedRules is the crawler allowlist: the order matters, a longer token must precede any
// token it contains ("applebot-extended" before "applebot"). Class assignments follow the
// operators' own documentation (OpenAI, Anthropic, Perplexity, Google, Meta, Apple) cross-checked
// with ai-robots-txt/ai.robots.txt (snapshot 2026-12-19, v2.3). Keep the list near 50 entries:
// every name becomes a Prometheus label value.
func curatedRules() []namedRule {
	return []namedRule{
		// AI training
		{"gptbot", "gptbot", ClassAITraining},
		{"claudebot", "claudebot", ClassAITraining},
		{"anthropic-ai", "anthropic-ai", ClassAITraining},
		{"ccbot", "ccbot", ClassAITraining},
		{"google-extended", "google-extended", ClassAITraining},
		{"applebot-extended", "applebot-extended", ClassAITraining},
		{"bytespider", "bytespider", ClassAITraining},
		{"meta-externalagent", "meta-externalagent", ClassAITraining},
		{"facebookbot", "facebookbot", ClassAITraining},
		{"amazonbot", "amazonbot", ClassAITraining},
		{"cohere-ai", "cohere-ai", ClassAITraining},
		{"diffbot", "diffbot", ClassAITraining},
		{"timpibot", "timpibot", ClassAITraining},
		{"imagesiftbot", "imagesiftbot", ClassAITraining},
		{"ai2bot", "ai2bot", ClassAITraining},

		// AI search (index content to answer queries)
		{"oai-searchbot", "oai-searchbot", ClassAISearch},
		{"claude-searchbot", "claude-searchbot", ClassAISearch},
		{"perplexitybot", "perplexitybot", ClassAISearch},
		{"youbot", "youbot", ClassAISearch},

		// AI assistants (fetch triggered by a user prompt)
		{"chatgpt-user", "chatgpt-user", ClassAIAssistant},
		{"claude-user", "claude-user", ClassAIAssistant},
		{"perplexity-user", "perplexity-user", ClassAIAssistant},
		{"meta-externalfetcher", "meta-externalfetcher", ClassAIAssistant},
		{"duckassistbot", "duckassistbot", ClassAIAssistant},

		// Search engines
		{"googlebot", "googlebot", ClassSearchEngine},
		{"bingbot", "bingbot", ClassSearchEngine},
		{"yandexbot", "yandexbot", ClassSearchEngine},
		{"baiduspider", "baiduspider", ClassSearchEngine},
		{"duckduckbot", "duckduckbot", ClassSearchEngine},
		{"applebot", "applebot", ClassSearchEngine},
		{"slurp", "slurp", ClassSearchEngine},
		{"petalbot", "petalbot", ClassSearchEngine},

		// SEO tools
		{"ahrefsbot", "ahrefsbot", ClassSEOTool},
		{"semrushbot", "semrushbot", ClassSEOTool},
		{"mj12bot", "mj12bot", ClassSEOTool},
		{"dotbot", "dotbot", ClassSEOTool},
		{"blexbot", "blexbot", ClassSEOTool},
		{"dataforseobot", "dataforseobot", ClassSEOTool},
		{"serpstatbot", "serpstatbot", ClassSEOTool},
		{"screaming frog", "screaming-frog", ClassSEOTool},

		// Social link previews
		{"slackbot", "slackbot", ClassSocialPreview},
		{"twitterbot", "twitterbot", ClassSocialPreview},
		{"facebookexternalhit", "facebookexternalhit", ClassSocialPreview},
		{"linkedinbot", "linkedinbot", ClassSocialPreview},
		{"discordbot", "discordbot", ClassSocialPreview},
		{"telegrambot", "telegrambot", ClassSocialPreview},
		{"whatsapp", "whatsapp", ClassSocialPreview},

		// Monitoring
		{"uptimerobot", "uptimerobot", ClassMonitoring},
		{"betteruptime", "betterstack", ClassMonitoring},
		{"better stack", "betterstack", ClassMonitoring},
		{"pingdom", "pingdom", ClassMonitoring},
		{"statuscake", "statuscake", ClassMonitoring},
		{"cloudflare-healthchecks", "cloudflare-healthchecks", ClassMonitoring},
	}
}

// Crawlers returns every crawler label value the classifier can emit, plus CrawlerOther and
// CrawlerNone. It is the bounded label set for metrics.
func Crawlers() []string {
	seen := map[string]struct{}{CrawlerOther: {}, CrawlerNone: {}}
	out := []string{CrawlerOther, CrawlerNone}
	for _, r := range curatedRules() {
		if _, ok := seen[r.crawler]; !ok {
			seen[r.crawler] = struct{}{}
			out = append(out, r.crawler)
		}
	}
	return out
}
