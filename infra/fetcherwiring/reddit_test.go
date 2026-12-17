package fetcherwiring_test

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Mundo-Dolphins/phins-news-engine/infra/config"
	"github.com/Mundo-Dolphins/phins-news-engine/infra/fetcherwiring"
	"github.com/Mundo-Dolphins/phins-news-engine/infra/sourcesfile"
	appout "github.com/Mundo-Dolphins/phins-news-engine/ports/out"
)

// listingScraper serves a rendered subreddit listing and records its requests.
type listingScraper struct {
	html     string
	requests []appout.ScrapeRequest
}

func (s *listingScraper) Scrape(_ context.Context, req appout.ScrapeRequest) (appout.ScrapeResult, error) {
	s.requests = append(s.requests, req)
	return appout.ScrapeResult{FinalURL: req.URL, StatusCode: 200, HTML: s.html, FetchedAt: time.Now().UTC()}, nil
}

// redditListingHTML serves one post an hour old: the listing is filtered by
// age (MaxAgeHours), so a fixed timestamp would age out of the window and
// fail the test some days after it was written.
func redditListingHTML(now time.Time) string {
	return `<html><body><shreddit-post id="t3_1abc" ` +
		`permalink="/r/example/comments/1abc/hello/" post-title="Isotopes sign a catcher" ` +
		`author="gm" created-timestamp="` + now.Add(-time.Hour).UTC().Format("2006-01-02T15:04:05.000000-0700") + `" post-type="text">` +
		`<div property="schema:articleBody" dir="auto">Signed today.</div></shreddit-post>` +
		`</body></html>`
}

func redditCatalog(transport string) *sourcesfile.Sources {
	return &sourcesfile.Sources{
		Reddit: sourcesfile.RedditConfig{Feeds: []sourcesfile.RedditFeedConfig{{
			Subreddit: "example_isotopes", Mode: "new", Transport: transport,
			SourceType: "social", IntervalMinutes: 10, MaxItemsPerCycle: 15, MaxAgeHours: 48, Enabled: true,
		}}},
	}
}

// activeCatalog keeps one unrelated RSS source up, so a build's outcome is
// decided by the reddit entry instead of by "no active source at all".
func activeCatalog(transport string) *sourcesfile.Sources {
	c := redditCatalog(transport)
	c.RSSFeeds = []sourcesfile.RSSFeedConfig{{
		Name: "Feed", URL: "https://x/feed.xml", IntervalMinutes: 5,
		MaxItemsPerCycle: 20, MaxAgeHours: 999999, Enabled: true,
	}}
	return c
}

func redditConfig() *config.Config {
	cfg := baseConfig()
	cfg.FetchSources.Reddit = config.SourceCategoryConfig{Enabled: true}
	cfg.FetchSources.RSS = config.SourceCategoryConfig{Enabled: true}
	cfg.ScrapingService = config.ScrapingServiceConfig{Enabled: true, APIKey: "test-key"}
	return cfg
}

func TestBuild_RedditScrapingServiceTransport_FetchesRenderedListing(t *testing.T) {
	scraper := &listingScraper{html: redditListingHTML(time.Now())}
	cfg := redditConfig()

	ext := fetcherwiring.Extensions{Scraper: func(*config.Config, appout.Logger) appout.Scraper { return scraper }}
	fetcher, report, err := fetcherwiring.Build(cfg, redditCatalog(sourcesfile.RedditTransportScrapingService), config.ProfileLocal, fixedClock{t: time.Now()}, noopLogger{}, ext)
	if err != nil {
		t.Fatalf("Build() error = %v", err)
	}

	articles, err := fetcher.Fetch(context.Background())
	if err != nil {
		t.Fatalf("Fetch() error = %v", err)
	}
	if len(articles) != 1 {
		t.Fatalf("Fetch() returned %d articles, want 1", len(articles))
	}
	if articles[0].Title != "Isotopes sign a catcher" {
		t.Errorf("Title = %q", articles[0].Title)
	}
	if len(scraper.requests) != 1 || scraper.requests[0].Mode != appout.ScrapeModeBrowser {
		t.Errorf("requests = %+v, want one browser request", scraper.requests)
	}

	for i := range report.Entries {
		if report.Entries[i].Category == "reddit" {
			if !report.Entries[i].Active {
				t.Errorf("report reddit entry = %+v, want Active", report.Entries[i])
			}
			return
		}
	}
	t.Error("report has no reddit entry")
}

func TestBuild_RedditTransportWithoutScraper_DepMissing(t *testing.T) {
	cfg := redditConfig()

	// No Extensions.Scraper: the category reports the missing dependency.
	_, report, err := fetcherwiring.Build(cfg, activeCatalog(sourcesfile.RedditTransportScrapingService), config.ProfileLocal, fixedClock{t: time.Now()}, noopLogger{}, fetcherwiring.Extensions{})
	if err != nil {
		t.Fatalf("Build(local) error = %v", err)
	}
	for i := range report.Entries {
		if report.Entries[i].Category == "reddit" {
			if report.Entries[i].Active {
				t.Errorf("reddit entry = %+v, want inactive", report.Entries[i])
			}
			if !strings.Contains(report.Entries[i].Reason, "Scraping Service") {
				t.Errorf("Reason = %q, want it to name the Scraping Service", report.Entries[i].Reason)
			}
			return
		}
	}
	t.Error("report has no reddit entry")
}

func TestBuild_RedditTransportWithoutScraper_IsFatalInProduction(t *testing.T) {
	cfg := redditConfig()

	_, _, err := fetcherwiring.Build(cfg, activeCatalog(sourcesfile.RedditTransportScrapingService), config.ProfileProduction, fixedClock{t: time.Now()}, noopLogger{}, fetcherwiring.Extensions{})
	if err == nil {
		t.Fatal("Build(production) error = nil, want fatal: the only reddit entry needs the Scraping Service")
	}
}

func TestBuild_RedditMixedTransportsKeepsTheBuildableEntry(t *testing.T) {
	cfg := redditConfig()
	catalog := &sourcesfile.Sources{
		RSSFeeds: activeCatalog("").RSSFeeds,
		Reddit: sourcesfile.RedditConfig{Feeds: []sourcesfile.RedditFeedConfig{
			{Subreddit: "needs_scraper", Mode: "new", Transport: sourcesfile.RedditTransportScrapingService,
				SourceType: "social", IntervalMinutes: 10, MaxItemsPerCycle: 15, MaxAgeHours: 48, Enabled: true},
			{Subreddit: "legacy_rss", Mode: "new", Transport: sourcesfile.RedditTransportRSS,
				SourceType: "social", IntervalMinutes: 10, MaxItemsPerCycle: 15, MaxAgeHours: 48, Enabled: true},
		}},
	}

	// No scraper: the category reports the missing dependency while the
	// entry that needs no dependency keeps running (local degrades).
	fetcher, report, err := fetcherwiring.Build(cfg, catalog, config.ProfileLocal, fixedClock{t: time.Now()}, noopLogger{}, fetcherwiring.Extensions{})
	if err != nil {
		t.Fatalf("Build(local) error = %v", err)
	}
	if fetcher == nil {
		t.Fatal("Build() returned a nil fetcher")
	}
	for i := range report.Entries {
		if report.Entries[i].Category == "reddit" {
			e := report.Entries[i]
			if e.Active {
				t.Errorf("reddit entry = %+v, want inactive while an entry is missing its dependency", e)
			}
			if !strings.Contains(e.Reason, "other entries are active") {
				t.Errorf("Reason = %q, want it to mention the active entries", e.Reason)
			}
			return
		}
	}
	t.Error("report has no reddit entry")
}

func TestBuild_RedditDefaultTransportNeedsNoScraper(t *testing.T) {
	// An entry without `transport` keeps the legacy `.rss` fetcher: Reddit
	// retired those endpoints on 2026-11-13, so the catalog must opt into
	// scraping_service. What this test pins is the wiring contract — no
	// out.Scraper is required for the default transport.
	cfg := redditConfig()

	fetcher, report, err := fetcherwiring.Build(cfg, redditCatalog(""), config.ProfileLocal, fixedClock{t: time.Now()}, noopLogger{}, fetcherwiring.Extensions{})
	if err != nil {
		t.Fatalf("Build() error = %v", err)
	}
	if fetcher == nil {
		t.Fatal("Build() returned a nil fetcher")
	}
	for i := range report.Entries {
		if report.Entries[i].Category == "reddit" {
			if !report.Entries[i].Active {
				t.Errorf("reddit entry = %+v, want Active", report.Entries[i])
			}
			return
		}
	}
	t.Error("report has no reddit entry")
}
