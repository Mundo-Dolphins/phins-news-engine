package out

import (
	"context"
	"time"

	"github.com/Mundo-Dolphins/phins-news-engine/domain/publishing"
)

// DeliveredPublication is one delivered outbox row with the article behind it.
type DeliveredPublication struct {
	ArticleID   string
	Destination publishing.Destination
	SentAt      time.Time
	// Title, Summary, URL and SourceID come from the article. URL is the
	// canonical URL, or the original one when that is empty.
	Title, Summary, URL, SourceID string
}

// PublicationLog reads what was delivered. It is read-only.
type PublicationLog interface {
	// DeliveredBetween lists rows delivered on dest with delivery time in
	// [from, to), oldest first. The delivery time is sent_at, or updated_at
	// when a delivered row has no sent_at. Rows hanging from the placeholder
	// articles of timed events and tasks are not listed: only publications
	// of real articles are.
	DeliveredBetween(ctx context.Context, dest publishing.Destination, from, to time.Time) ([]DeliveredPublication, error)

	// LastDeliveredBefore returns the article_id and the raw payload of the
	// newest delivered outbox row on dest whose article_id sorts in
	// [prefix, beforeID), or "", "" when there is none. Handlers remember
	// what they already published with it: task threads ("task:<kind>:<key>")
	// are exactly the rows DeliveredBetween excludes, and a date key sorts
	// with the id, so a prefix and an exclusive upper bound pick the newest
	// thread before a given day.
	LastDeliveredBefore(ctx context.Context, dest publishing.Destination, prefix, beforeID string) (articleID, payload string, err error)
}

// LoggedArticle is one stored article as ArticleLog returns it.
type LoggedArticle struct {
	ID, SourceID, Title, Summary, URL string
	PublishedAt                       time.Time
}

// ArticleLog reads stored articles. It is read-only.
type ArticleLog interface {
	// ArticlesBetween lists stored articles of the given sources with
	// published_at in [from, to), oldest first, any status. An empty source
	// list returns an empty list.
	ArticlesBetween(ctx context.Context, sourceIDs []string, from, to time.Time) ([]LoggedArticle, error)
}
