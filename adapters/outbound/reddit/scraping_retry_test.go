// adapters/outbound/reddit/scraping_retry_test.go
//
// Internal test file: it shortens the package-level retry backoff, which the
// external test package cannot reach.
package reddit

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	appout "github.com/Mundo-Dolphins/phins-news-engine/ports/out"
)

// retryScraper answers from a queue of HTML bodies and records every request.
type retryScraper struct {
	bodies []string
	err    error
	calls  int
	// onCall runs inside Scrape, after the call is recorded. A test uses it to
	// cancel the context while the fetcher is waiting to retry, which keeps the
	// cancellation deterministic instead of racing a timer.
	onCall func()
}

func (s *retryScraper) Scrape(_ context.Context, req appout.ScrapeRequest) (appout.ScrapeResult, error) {
	idx := s.calls
	s.calls++
	if s.onCall != nil {
		s.onCall()
	}
	if s.err != nil {
		return appout.ScrapeResult{}, s.err
	}
	body := ""
	if idx < len(s.bodies) {
		body = s.bodies[idx]
	}
	return appout.ScrapeResult{FinalURL: req.URL, StatusCode: 200, HTML: body, FetchedAt: time.Now().UTC()}, nil
}

type silentLogger struct{}

func (silentLogger) Debug(string, ...any) {}
func (silentLogger) Info(string, ...any)  {}
func (silentLogger) Warn(string, ...any)  {}
func (silentLogger) Error(string, error, ...any) {}

// fastBackoff replaces the production pacing for the duration of a test.
func fastBackoff(t *testing.T) {
	t.Helper()
	original := listingRetryBackoff
	listingRetryBackoff = []time.Duration{time.Millisecond, time.Millisecond}
	t.Cleanup(func() { listingRetryBackoff = original })
}

const retryListing = `<html><body><shreddit-feed><shreddit-post id="t3_1" ` +
	`permalink="/r/sprisotopes/comments/1/x/" post-title="hello" author="u" ` +
	`created-timestamp="2026-12-15T07:12:12.463000+0000" post-type="text">` +
	`</shreddit-post></shreddit-feed></body></html>`

const unhydratedShell = `<html><body><div id="shell">Just a moment...</div></body></html>`

func newRetryFetcher(scraper appout.Scraper) *ScraperFetcher {
	return NewScraperFetcher([]FeedConfig{{Subreddit: "sprisotopes", SourceType: "social"}}, scraper, silentLogger{})
}

func TestFetch_RecoversFromAnUnhydratedRender(t *testing.T) {
	fastBackoff(t)
	scraper := &retryScraper{bodies: []string{unhydratedShell, retryListing}}

	articles, err := newRetryFetcher(scraper).Fetch(context.Background())
	if err != nil {
		t.Fatalf("Fetch() error = %v, want the retry to recover", err)
	}
	if len(articles) != 1 {
		t.Errorf("articles = %d, want 1", len(articles))
	}
	if scraper.calls != 2 {
		t.Errorf("scrape calls = %d, want 2 (one retry)", scraper.calls)
	}
}

func TestFetch_GivesUpAfterTheConfiguredAttempts(t *testing.T) {
	fastBackoff(t)
	scraper := &retryScraper{bodies: []string{unhydratedShell}}

	articles, err := newRetryFetcher(scraper).Fetch(context.Background())
	if err == nil {
		t.Fatal("Fetch() error = nil, want the exhausted-listing error")
	}
	if !errors.Is(err, errNoListingPosts) {
		t.Errorf("err = %v, want it to wrap errNoListingPosts", err)
	}
	if !strings.Contains(err.Error(), "after 3 attempts") {
		t.Errorf("err = %v, want it to say how many attempts were made", err)
	}
	if articles != nil {
		t.Errorf("articles = %+v, want nil", articles)
	}
	if scraper.calls != defaultListingAttempts {
		t.Errorf("scrape calls = %d, want %d", scraper.calls, defaultListingAttempts)
	}
}

func TestFetch_DoesNotRetryTransportErrors(t *testing.T) {
	fastBackoff(t)
	scraper := &retryScraper{err: appout.ErrRateLimited}

	if _, err := newRetryFetcher(scraper).Fetch(context.Background()); !errors.Is(err, appout.ErrRateLimited) {
		t.Fatalf("err = %v, want the scraper error", err)
	}
	if scraper.calls != 1 {
		t.Errorf("scrape calls = %d, want 1: a rate limit is not fixed by calling again", scraper.calls)
	}
}

func TestWithListingAttempts_DisablesTheRetry(t *testing.T) {
	fastBackoff(t)
	scraper := &retryScraper{bodies: []string{unhydratedShell}}

	f := newRetryFetcher(scraper).WithListingAttempts(1)
	if _, err := f.Fetch(context.Background()); err == nil {
		t.Fatal("Fetch() error = nil, want the exhausted-listing error")
	}
	if scraper.calls != 1 {
		t.Errorf("scrape calls = %d, want 1", scraper.calls)
	}
}

func TestWithListingAttempts_FallsBackToTheDefault(t *testing.T) {
	f := newRetryFetcher(&retryScraper{}).WithListingAttempts(0)
	if got := f.attempts(); got != defaultListingAttempts {
		t.Errorf("attempts() = %d, want %d", got, defaultListingAttempts)
	}
}

func TestFetch_StopsWaitingWhenTheContextIsCancelled(t *testing.T) {
	fastBackoff(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	// The first render cancels the context, so the retry pause is entered with
	// the context already done and the backoff timer still pending.
	scraper := &retryScraper{bodies: []string{unhydratedShell}, onCall: cancel}

	if _, err := newRetryFetcher(scraper).Fetch(ctx); !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want context.Canceled", err)
	}
	if scraper.calls != 1 {
		t.Errorf("scrape calls = %d, want 1: the retry wait is cut short", scraper.calls)
	}
}