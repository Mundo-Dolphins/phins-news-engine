// adapters/outbound/reddit/scraping_test.go
package reddit_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Mundo-Dolphins/phins-news-engine/adapters/outbound/reddit"
	"github.com/Mundo-Dolphins/phins-news-engine/domain/article"
	appout "github.com/Mundo-Dolphins/phins-news-engine/ports/out"
)

// fakeScraper is an in-memory out.Scraper: it answers every request from a
// table and records what it was asked for.
type fakeScraper struct {
	html     string
	err      error
	requests []appout.ScrapeRequest
}

func (s *fakeScraper) Scrape(_ context.Context, req appout.ScrapeRequest) (appout.ScrapeResult, error) {
	s.requests = append(s.requests, req)
	if s.err != nil {
		return appout.ScrapeResult{}, s.err
	}
	return appout.ScrapeResult{
		FinalURL:   req.URL,
		StatusCode: 200,
		HTML:       s.html,
		FetchedAt:  time.Now().UTC(),
	}, nil
}

// card builds one `<shreddit-post>` element the way Reddit's listing pages
// emit them (attribute order and extra attributes are irrelevant).
func card(attrs map[string]string, inner string) string {
	var b strings.Builder
	b.WriteString("<shreddit-post")
	for _, k := range []string{"id", "permalink", "post-title", "author", "created-timestamp", "post-type", "domain", "subreddit-prefixed-name"} {
		if v, ok := attrs[k]; ok {
			fmt.Fprintf(&b, ` %s=%q`, k, v)
		}
	}
	b.WriteString(">")
	b.WriteString(inner)
	b.WriteString("</shreddit-post>")
	return b.String()
}

func listing(cards ...string) string {
	return "<html><body><shreddit-feed>" + strings.Join(cards, "") + "</shreddit-feed></body></html>"
}

const textCardBody = `<shreddit-post-text-body><a slot="text-body"><div ` +
	`id="t3_1yla9i5-post-rtjson-content" property="schema:articleBody" dir="auto">` +
	"<p>First   pick?\n\nCan we draft him?</p></div></a></shreddit-post-text-body>"

const imageCardBody = `<a-faceplate-partial>` +
	`<img src="https://preview.redd.it/jets-offered-v0-wqnq.jpeg?width=640&amp;crop=smart&amp;auto=webp&amp;s=abc">` +
	`<img src="https://styles.redditmedia.com/t5_26nfur/profileIcon_x.jpg?width=64">` +
	`<img src="https://i.redd.it/wqnqijr7dm7i1.jpeg">` +
	`</a-faceplate-partial>`

func TestScraperFetch_MapsListingCards(t *testing.T) {
	scraper := &fakeScraper{html: listing(
		card(map[string]string{
			"id":                "t3_1yla9i5",
			"permalink":         "/r/sprisotopes/comments/1yla9i5/isotopes_draft_board/",
			"post-title":        "Isotopes draft board",
			"author":            "NoAcadia8944",
			"created-timestamp": "2026-12-15T07:12:12.463000+0000",
			"post-type":         "text",
			"domain":            "self.sprisotopes",
		}, textCardBody),
		card(map[string]string{
			"id":                "t3_1yl2zfb",
			"permalink":         "/r/sprisotopes/comments/1yl2zfb/jets_offered_3_picks/",
			"post-title":        "Jets offered 3 picks",
			"author":            "Winterclaw42",
			"created-timestamp": "2026-12-15T01:25:46.332000+0000",
			"post-type":         "image",
			"domain":            "i.redd.it",
		}, imageCardBody),
	)}

	f := reddit.NewScraperFetcher([]reddit.FeedConfig{{Subreddit: "sprisotopes", Mode: "new", SourceType: "social"}}, scraper, noopLogger{})
	articles, err := f.Fetch(context.Background())
	if err != nil {
		t.Fatalf("Fetch() error = %v", err)
	}
	if len(articles) != 2 {
		t.Fatalf("len(articles) = %d, want 2: %+v", len(articles), articles)
	}

	text := articles[0]
	if text.ExternalID != "t3_1yla9i5" {
		t.Errorf("ExternalID = %q", text.ExternalID)
	}
	if text.Title != "Isotopes draft board" || text.Author != "NoAcadia8944" {
		t.Errorf("Title/Author = %q/%q", text.Title, text.Author)
	}
	if want := time.Date(2026, 12, 15, 7, 12, 12, 463000000, time.UTC); !text.PublishedAt.Equal(want) {
		t.Errorf("PublishedAt = %v, want %v", text.PublishedAt, want)
	}
	if want := "https://www.reddit.com/r/sprisotopes/comments/1yla9i5/isotopes_draft_board/"; text.OriginalURL != want {
		t.Errorf("OriginalURL = %q, want %q", text.OriginalURL, want)
	}
	if want := "First pick? Can we draft him?"; text.Summary != want {
		t.Errorf("Summary = %q, want %q", text.Summary, want)
	}
	if text.Source.Name != "r/sprisotopes" || text.Source.Type != "reddit" || text.Source.ID.String() != "reddit:reddit-sprisotopes" {
		t.Errorf("Source = %+v", text.Source)
	}
	if text.Status != article.StatusFetched {
		t.Errorf("Status = %q", text.Status)
	}
	if text.Metadata != nil {
		t.Errorf("Metadata = %v, want nil for a text post", text.Metadata)
	}

	image := articles[1]
	var media []struct {
		URL  string `json:"url"`
		Type string `json:"type"`
	}
	if err := json.Unmarshal([]byte(image.Metadata[article.MetadataMediaImages]), &media); err != nil {
		t.Fatalf("media_images is not the expected JSON array: %v (%q)", err, image.Metadata[article.MetadataMediaImages])
	}
	if len(media) != 1 || media[0].URL != "https://i.redd.it/wqnqijr7dm7i1.jpeg" || media[0].Type != "image/jpeg" {
		t.Errorf("media = %+v, want the i.redd.it original", media)
	}
}

func TestScraperFetch_RequestsRenderedListing(t *testing.T) {
	scraper := &fakeScraper{html: listing(card(map[string]string{
		"id":         "t3_1",
		"permalink":  "/r/sprisotopes/comments/1/x/",
		"post-title": "t",
	}, ""))}

	f := reddit.NewScraperFetcher([]reddit.FeedConfig{{Subreddit: "sprisotopes", SourceType: "community"}}, scraper, noopLogger{})
	if _, err := f.Fetch(context.Background()); err != nil {
		t.Fatalf("Fetch() error = %v", err)
	}
	if len(scraper.requests) != 1 {
		t.Fatalf("requests = %d, want 1", len(scraper.requests))
	}
	req := scraper.requests[0]
	if req.Mode != appout.ScrapeModeBrowser {
		t.Errorf("Mode = %q, want browser", req.Mode)
	}
	if !req.ForceRefresh {
		t.Error("ForceRefresh = false, want true (a cached listing hides posts)")
	}
	if !strings.HasSuffix(req.URL, "/r/sprisotopes/new/") {
		t.Errorf("URL = %q, want the /new/ listing", req.URL)
	}
}

func TestScraperFetch_DropsStaleAndIncompleteCards(t *testing.T) {
	old := time.Now().UTC().Add(-72 * time.Hour).Format("2006-01-02T15:04:05.000000-0700")
	scraper := &fakeScraper{html: listing(
		card(map[string]string{
			"id": "t3_old", "permalink": "/r/sprisotopes/comments/1/old/", "post-title": "old",
			"created-timestamp": old,
		}, ""),
		card(map[string]string{"id": "t3_notitle", "permalink": "/r/sprisotopes/comments/2/x/"}, ""),
		card(map[string]string{"permalink": "/r/sprisotopes/comments/3/x/", "post-title": "no id"}, ""),
	)}

	f := reddit.NewScraperFetcher([]reddit.FeedConfig{{Subreddit: "sprisotopes", MaxAge: 48 * time.Hour}}, scraper, noopLogger{})
	articles, err := f.Fetch(context.Background())
	if err != nil {
		t.Fatalf("Fetch() error = %v", err)
	}
	if len(articles) != 1 {
		t.Fatalf("articles = %+v, want only the card with an id and a title", articles)
	}
	// No `id` attribute: the permalink's base36 id becomes the external id.
	if articles[0].ExternalID != "t3_3" {
		t.Errorf("ExternalID = %q, want t3_3", articles[0].ExternalID)
	}
	if articles[0].PublishedAt.IsZero() {
		t.Error("PublishedAt is zero, want the fetch time")
	}
}

func TestScraperFetch_DeduplicatesWithinCall(t *testing.T) {
	attrs := map[string]string{
		"id": "t3_dup", "permalink": "/r/sprisotopes/comments/1/x/", "post-title": "dup",
	}
	scraper := &fakeScraper{html: listing(card(attrs, ""), card(attrs, ""))}

	f := reddit.NewScraperFetcher([]reddit.FeedConfig{{Subreddit: "sprisotopes"}}, scraper, noopLogger{})
	articles, err := f.Fetch(context.Background())
	if err != nil {
		t.Fatalf("Fetch() error = %v", err)
	}
	if len(articles) != 1 {
		t.Errorf("articles = %d, want 1", len(articles))
	}
}

func TestScraperFetch_PageWithoutCardsIsAFailure(t *testing.T) {
	logger := &recordingLogger{}
	scraper := &fakeScraper{html: "<html><body><h1>Just a moment...</h1></body></html>"}

	// One attempt: the retry policy itself is covered by the retry tests, and
	// this one only asserts that an empty listing is a failure rather than a
	// silent "nothing new".
	f := reddit.NewScraperFetcher([]reddit.FeedConfig{{Subreddit: "sprisotopes"}}, scraper, logger).
		WithListingAttempts(1)
	articles, err := f.Fetch(context.Background())
	if err == nil {
		t.Fatal("Fetch() error = nil, want the every-feed-failed error")
	}
	if !strings.Contains(err.Error(), "shreddit-post") {
		t.Errorf("err = %v, want it to name the missing element", err)
	}
	if len(scraper.requests) != 1 {
		t.Errorf("scrape calls = %d, want 1", len(scraper.requests))
	}
	if articles != nil {
		t.Errorf("articles = %+v, want nil", articles)
	}
	if len(logger.lines) == 0 {
		t.Error("no warning was logged")
	}
}

func TestScraperFetch_PartialFailureKeepsTheOtherFeed(t *testing.T) {
	scraper := &fakeScraper{html: listing(card(map[string]string{
		"id": "t3_1", "permalink": "/r/ok/comments/1/x/", "post-title": "ok",
	}, ""))}

	f := reddit.NewScraperFetcher([]reddit.FeedConfig{
		{Subreddit: "broken subreddit!", Mode: "new"},
		{Subreddit: "ok", Mode: "new"},
	}, scraper, noopLogger{})
	articles, err := f.Fetch(context.Background())
	if err != nil {
		t.Fatalf("Fetch() error = %v, want nil while one feed works", err)
	}
	if len(articles) != 1 || articles[0].Source.Name != "r/ok" {
		t.Errorf("articles = %+v, want only the working feed's post", articles)
	}
}

func TestScraperFetch_ScraperErrorIsReturned(t *testing.T) {
	scraper := &fakeScraper{err: appout.ErrRateLimited}
	f := reddit.NewScraperFetcher([]reddit.FeedConfig{{Subreddit: "sprisotopes"}}, scraper, noopLogger{})
	_, err := f.Fetch(context.Background())
	if !errors.Is(err, appout.ErrRateLimited) {
		t.Errorf("err = %v, want it to wrap ErrRateLimited", err)
	}
}

func TestScraperFetch_MissingScraperIsAnError(t *testing.T) {
	f := reddit.NewScraperFetcher([]reddit.FeedConfig{{Subreddit: "sprisotopes"}}, nil, noopLogger{})
	if _, err := f.Fetch(context.Background()); err == nil {
		t.Fatal("Fetch() error = nil, want an error when no scraper is configured")
	}
}

func TestScraperFetch_ImagePostTypesOnly(t *testing.T) {
	preview := `<img src="https://preview.redd.it/poster-v0-abc.jpeg?width=640&amp;crop=smart">`
	bare := `<img src="https://preview.redd.it/poster-v0-abc.jpeg">`

	cases := []struct {
		name    string
		postTyp string
		body    string
		wantURL string
	}{
		{"video poster is not media", "video", preview, ""},
		{"image falls back to the derivative", "image", preview, "https://preview.redd.it/poster-v0-abc.jpeg?width=640&crop=smart"},
		{"bare preview URL is rejected", "image", bare, ""},
		{"gallery keeps derivatives", "gallery", preview, "https://preview.redd.it/poster-v0-abc.jpeg?width=640&crop=smart"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			scraper := &fakeScraper{html: listing(card(map[string]string{
				"id": "t3_1", "permalink": "/r/sprisotopes/comments/1/x/", "post-title": "t", "post-type": tc.postTyp,
			}, tc.body))}
			f := reddit.NewScraperFetcher([]reddit.FeedConfig{{Subreddit: "sprisotopes"}}, scraper, noopLogger{})
			articles, err := f.Fetch(context.Background())
			if err != nil {
				t.Fatalf("Fetch() error = %v", err)
			}
			got := articles[0].Metadata[article.MetadataMediaImages]
			if tc.wantURL == "" {
				if got != "" {
					t.Errorf("media_images = %q, want none", got)
				}
				return
			}
			// json.Marshal escapes "&" as \u0026, so compare decoded values.
			var media []struct {
				URL  string `json:"url"`
				Type string `json:"type"`
			}
			if err := json.Unmarshal([]byte(got), &media); err != nil {
				t.Fatalf("media_images = %q: %v", got, err)
			}
			if len(media) != 1 || media[0].URL != tc.wantURL || media[0].Type != "image/jpeg" {
				t.Errorf("media_images = %+v, want one jpeg at %q", media, tc.wantURL)
			}
		})
	}
}

func TestScraperFetch_WithImageHosts(t *testing.T) {
	scraper := &fakeScraper{html: listing(card(map[string]string{
		"id": "t3_1", "permalink": "/r/sprisotopes/comments/1/x/", "post-title": "t", "post-type": "image",
	}, imageCardBody))}

	f := reddit.NewScraperFetcher([]reddit.FeedConfig{{Subreddit: "sprisotopes"}}, scraper, noopLogger{}).
		WithImageHosts("i.redd.it")
	articles, err := f.Fetch(context.Background())
	if err != nil {
		t.Fatalf("Fetch() error = %v", err)
	}
	if !strings.Contains(articles[0].Metadata[article.MetadataMediaImages], "i.redd.it") {
		t.Errorf("media_images = %q, want the i.redd.it original", articles[0].Metadata[article.MetadataMediaImages])
	}

	f2 := reddit.NewScraperFetcher([]reddit.FeedConfig{{Subreddit: "sprisotopes"}}, scraper, noopLogger{}).
		WithImageHosts("preview.redd.it")
	articles2, err := f2.Fetch(context.Background())
	if err != nil {
		t.Fatalf("Fetch() error = %v", err)
	}
	if !strings.Contains(articles2[0].Metadata[article.MetadataMediaImages], "preview.redd.it") {
		t.Errorf("media_images = %q, want the preview derivative", articles2[0].Metadata[article.MetadataMediaImages])
	}
}

func TestScraperFetch_ContextCancellationPropagates(t *testing.T) {
	scraper := &fakeScraper{html: listing(card(map[string]string{
		"id": "t3_1", "permalink": "/r/sprisotopes/comments/1/x/", "post-title": "t",
	}, ""))}
	f := reddit.NewScraperFetcher([]reddit.FeedConfig{{Subreddit: "sprisotopes"}}, scraper, noopLogger{})

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := f.Fetch(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
}
