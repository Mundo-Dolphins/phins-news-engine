// ScraperFetcher reads subreddit listings through the Scraping Service.
//
// Reddit ended its public `.rss` endpoints on 2026-11-13 (changelog "RSS feed
// support ending": feeds outside a moderated community have no replacement),
// so the RSS fetcher in reddit.go now fails with HTTP 404/429 forever. This
// fetcher asks the Scraping Service (ADR 0011's scraper port) for the
// *rendered* listing page https://www.reddit.com/r/<sub>/<mode>/ and reads the
// `<shreddit-post>` custom elements the page is built from. Their attributes
// carry everything needed — `id` (Reddit's own `t3_...` fullname, the same
// value the old feed's GUID held), `post-title`, `author`, `created-timestamp`
// and `permalink` — so no CSS class name is part of the contract.
//
// A listing page with zero `<shreddit-post>` elements is an error, not "nothing
// new": a private, renamed or throttled subreddit and a Reddit markup change
// both look like that, and the operator wants to hear about it (the
// compositefetcher turns repeated failures into an alert).
package reddit

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/Mundo-Dolphins/phins-news-engine/adapters/outbound/sourcefilter"
	"github.com/Mundo-Dolphins/phins-news-engine/domain/article"
	"github.com/Mundo-Dolphins/phins-news-engine/domain/source"
	appout "github.com/Mundo-Dolphins/phins-news-engine/ports/out"
	"github.com/PuerkitoBio/goquery"
)

// scraperImageHosts are the hosts whose <img> inside a post card becomes media
// metadata. i.redd.it serves the original upload; the two preview hosts serve
// resized derivatives and are only used when no original is on the page, and
// only with their query string intact (Reddit answers 403 to a bare preview
// URL).
var scraperImageHosts = []string{"i.redd.it", "preview.redd.it", "external-preview.redd.it"}

// previewHosts are the derivative-image hosts, checked before the extension.
var previewHosts = []string{"preview.redd.it", "external-preview.redd.it"}

// imagePostTypes are the post types whose picture is the post itself. A video
// card also carries a poster image; treating it as media would send the handler
// an OCR job for a frame instead of the content.
var imagePostTypes = map[string]bool{"image": true, "gallery": true, "crosspost": true}

// errNoListingPosts is returned when the rendered page holds no post card.
var errNoListingPosts = errors.New("reddit: rendered listing has no shreddit-post elements")

// defaultListingAttempts is how many times the listing is requested before the
// fetcher gives up on a subreddit. A browser render can come back unhydrated —
// the page chrome without a single post card — while the URL, the session and
// the service are all fine; that was seen once in three identical calls against
// the live service. Retrying recovers the blip inside the same cycle instead of
// losing a poll (and, at a 15-minute cadence, possibly a post).
const defaultListingAttempts = 3

// listingRetryBackoff paces the retries: the Scraping Service keeps a per-domain
// minimum delay, so an immediate second call would only trade a lost poll for a
// rate-limit error. A variable rather than a constant so tests can shorten it.
var listingRetryBackoff = []time.Duration{2 * time.Second, 5 * time.Second}

// listingTimestampLayouts are the shapes Reddit's `created-timestamp` attribute
// takes. The listing pages emit microseconds without a colon in the offset
// ("2026-12-15T07:12:12.463000+0000"), which RFC3339 does not accept; the
// others cover a feed-style value if Reddit ever changes the attribute.
var listingTimestampLayouts = []string{
	"2006-01-02T15:04:05.000000-0700",
	"2006-01-02T15:04:05.000000Z",
	"2006-01-02T15:04:05-0700",
	time.RFC3339,
	time.RFC3339Nano,
}

// spacesRe collapses the whitespace of a card's body text.
var spacesRe = regexp.MustCompile(`\s+`)

// permalinkIDRe pulls the base36 post id out of a permalink
// ("/r/x/comments/1yla9i5/some_title/").
var permalinkIDRe = regexp.MustCompile(`/comments/([^/?]+)/`)

// ScraperFetcher fetches every configured subreddit listing through the
// Scraping Service. BaseURL defaults to Reddit's real host; tests override it
// to point at an httptest.Server.
type ScraperFetcher struct {
	BaseURL        string
	feeds          []FeedConfig
	scraper        appout.Scraper
	logger         appout.Logger
	imageHosts     []string
	listingAttempt int
}

// NewScraperFetcher builds a ready ScraperFetcher pointed at the real
// reddit.com. scraper may be nil only if Fetch is never called: the wiring
// checks it before building the fetcher (see infra/fetcherwiring).
func NewScraperFetcher(feeds []FeedConfig, scraper appout.Scraper, logger appout.Logger) *ScraperFetcher {
	return &ScraperFetcher{BaseURL: defaultBaseURL, feeds: feeds, scraper: scraper, logger: logger, imageHosts: scraperImageHosts}
}

// WithImageHosts replaces the hosts whose images become media metadata.
func (f *ScraperFetcher) WithImageHosts(hosts ...string) *ScraperFetcher {
	f.imageHosts = hosts
	return f
}

// WithListingAttempts sets how many times a listing is requested before it
// counts as failed (defaultListingAttempts). One disables the retries; any other
// non-positive value keeps the default.
func (f *ScraperFetcher) WithListingAttempts(attempts int) *ScraperFetcher {
	f.listingAttempt = attempts
	return f
}

// attempts returns the configured request count, at least one.
func (f *ScraperFetcher) attempts() int {
	if f.listingAttempt > 0 {
		return f.listingAttempt
	}
	return defaultListingAttempts
}

var _ appout.Fetcher = (*ScraperFetcher)(nil)

// Fetch fetches every configured subreddit. A single subreddit's failure is
// logged and skipped — it never aborts the others — but when *every* feed
// failed the error is returned as well: the compositefetcher only counts a
// source as failing when its fetcher says so, and that is what turns a dead
// subreddit into an operator alert instead of a silent "nothing new".
func (f *ScraperFetcher) Fetch(ctx context.Context) ([]article.Article, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if f.scraper == nil {
		return nil, errors.New("reddit: ScraperFetcher has no scraper configured")
	}

	var all []article.Article
	var failures []error
	for _, feed := range f.feeds {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		items, err := f.fetchFeed(ctx, feed)
		if err != nil {
			f.logger.Warn("reddit: listing fetch failed", "subreddit", feed.Subreddit, "err", err.Error())
			failures = append(failures, fmt.Errorf("r/%s: %w", feed.Subreddit, err))
			continue
		}
		f.logger.Info("reddit: articles fetched", "subreddit", feed.Subreddit, "count", len(items))
		all = append(all, items...)
	}
	if len(failures) == len(f.feeds) && len(f.feeds) > 0 {
		return nil, errors.Join(failures...)
	}
	return all, nil
}

func (f *ScraperFetcher) fetchFeed(ctx context.Context, feed FeedConfig) ([]article.Article, error) {
	id, err := source.NewID(source.TypeReddit, "reddit-"+feed.Subreddit)
	if err != nil {
		return nil, fmt.Errorf("reddit: invalid subreddit %q: %w", feed.Subreddit, err)
	}
	mode := feed.Mode
	if mode == "" {
		mode = "new"
	}
	listingURL := fmt.Sprintf("%s/r/%s/%s/", f.BaseURL, feed.Subreddit, mode)

	// ForceRefresh: a cached listing is a stale listing, and posts missed
	// between two cycles are gone for good once they age out of the page.
	//
	// Only the "rendered without post cards" outcome is retried: a transport,
	// rate-limit or auth error will not fix itself seconds later, and the
	// compositefetcher's failure streak is what alerts the operator.
	var (
		cards *goquery.Selection
		aterr error
	)
	for attempt := 1; attempt <= f.attempts(); attempt++ {
		if attempt > 1 {
			wait := listingRetryBackoff[min(attempt-2, len(listingRetryBackoff)-1)]
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-time.After(wait):
			}
			f.logger.Warn("reddit: listing rendered without post cards; retrying",
				"subreddit", feed.Subreddit, "attempt", attempt)
		}

		result, err := f.scraper.Scrape(ctx, appout.ScrapeRequest{
			URL:          listingURL,
			Mode:         appout.ScrapeModeBrowser,
			ForceRefresh: true,
		})
		if err != nil {
			return nil, err
		}
		doc, err := goquery.NewDocumentFromReader(strings.NewReader(result.HTML))
		if err != nil {
			return nil, fmt.Errorf("reddit: parse listing: %w", err)
		}
		cards = doc.Find("shreddit-post")
		if cards.Length() > 0 {
			aterr = nil
			break
		}
		aterr = errNoListingPosts
	}
	if aterr != nil {
		return nil, fmt.Errorf("%w after %d attempts", aterr, f.attempts())
	}

	now := time.Now().UTC()
	seen := make(map[string]struct{}, cards.Length())
	var out []article.Article

	cards.Each(func(_ int, card *goquery.Selection) {
		post := parsePost(card, f.imageHosts, feed, id, now)
		if post == nil {
			return
		}
		if _, ok := seen[post.ExternalID]; ok {
			return
		}
		seen[post.ExternalID] = struct{}{}
		out = append(out, *post)
	})
	return out, nil
}

// parsePost maps one `<shreddit-post>` card to an article, or nil when the
// card is missing the fields an article needs or is older than the feed's
// max_age_hours.
func parsePost(card *goquery.Selection, imageHosts []string, feed FeedConfig, id source.ID, now time.Time) *article.Article {
	title := strings.TrimSpace(card.AttrOr("post-title", ""))
	permalink := strings.TrimSpace(card.AttrOr("permalink", ""))
	if title == "" || permalink == "" {
		return nil
	}

	publishedAt := parseListingTimestamp(card.AttrOr("created-timestamp", ""))
	if !publishedAt.IsZero() && feed.MaxAge > 0 && now.Sub(publishedAt) > feed.MaxAge {
		return nil
	}
	if publishedAt.IsZero() {
		publishedAt = now
	}

	externalID := postID(card.AttrOr("id", ""), permalink)
	if externalID == "" {
		return nil
	}

	return &article.Article{
		ExternalID:  externalID,
		OriginalURL: defaultBaseURL + permalink,
		Domain:      "reddit.com",
		Source: source.Source{
			ID:     id,
			Name:   "r/" + feed.Subreddit,
			Type:   source.TypeReddit,
			Domain: "reddit.com",
			URL:    defaultBaseURL + "/r/" + feed.Subreddit + "/",
		},
		Title:       title,
		Summary:     postBody(card),
		Author:      strings.TrimSpace(card.AttrOr("author", "")),
		PublishedAt: publishedAt,
		FetchedAt:   now,
		ContentType: sourcefilter.ContentTypeFor(feed.SourceType),
		Metadata:    postMedia(card, imageHosts),
		Status:      article.StatusFetched,
	}
}

// postID returns the post's stable id: the card's own `t3_...` attribute, else
// the base36 id from its permalink, else the permalink itself.
func postID(attrID, permalink string) string {
	if v := strings.TrimSpace(attrID); v != "" {
		return v
	}
	if m := permalinkIDRe.FindStringSubmatch(permalink); m != nil {
		return "t3_" + m[1]
	}
	return permalink
}

// postBody returns the card's body text, or "" for a post without one (an
// image post has none). The body element is addressed by its
// `property="schema:articleBody"` attribute, not by a class name.
func postBody(card *goquery.Selection) string {
	body := card.Find(`[property="schema:articleBody"]`).First()
	if body.Length() == 0 {
		return ""
	}
	return strings.TrimSpace(spacesRe.ReplaceAllString(body.Text(), " "))
}

// postMedia returns the metadata for the post's own picture, or nil when the
// post has none or none of its images is on an allowed host.
func postMedia(card *goquery.Selection, imageHosts []string) map[string]string {
	postType := strings.ToLower(strings.TrimSpace(card.AttrOr("post-type", "")))
	allowDerivatives := imagePostTypes[postType]

	var originals, derivatives []string
	card.Find("img").Each(func(_ int, img *goquery.Selection) {
		raw := strings.TrimSpace(img.AttrOr("src", ""))
		if raw == "" {
			return
		}
		u, err := url.Parse(raw)
		if err != nil || u.Scheme != "https" {
			return
		}
		host := strings.ToLower(u.Hostname())
		if !hostAllowed(host, imageHosts) {
			return
		}
		if _, ok := imageTypes[strings.ToLower(path.Ext(u.Path))]; !ok {
			return
		}
		if isPreviewHost(host) {
			// A bare preview URL is rejected by Reddit; the resize
			// parameters are part of the address.
			if u.RawQuery == "" {
				return
			}
			if allowDerivatives {
				derivatives = append(derivatives, u.String())
			}
			return
		}
		originals = append(originals, u.String())
	})

	if len(originals) > 0 {
		return imageMetadata(originals[0])
	}
	if len(derivatives) > 0 {
		return imageMetadata(derivatives[0])
	}
	return nil
}

func isPreviewHost(host string) bool {
	for _, h := range previewHosts {
		if host == h {
			return true
		}
	}
	return false
}

// parseListingTimestamp parses a `created-timestamp` value, returning the zero
// time when it is missing or unparseable (the caller then stamps the fetch).
func parseListingTimestamp(raw string) time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}
	}
	for _, layout := range listingTimestampLayouts {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.UTC()
		}
	}
	return time.Time{}
}

// imageMetadata returns the `media_images` metadata the event handlers read:
// a JSON array with one {"url","type"} object.
func imageMetadata(rawURL string) map[string]string {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return nil
	}
	typ, _ := imageTypes[strings.ToLower(path.Ext(parsed.Path))]
	b, err := json.Marshal([]mediaImage{{URL: rawURL, Type: typ}})
	if err != nil {
		return nil
	}
	return map[string]string{article.MetadataMediaImages: string(b)}
}

// mediaImage is one entry of the `media_images` metadata array.
type mediaImage struct {
	URL  string `json:"url"`
	Type string `json:"type"`
}
