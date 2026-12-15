package publishing_test

import (
	"regexp"
	"testing"
	"time"

	"github.com/Mundo-Dolphins/phins-news-engine/domain/article"
	"github.com/Mundo-Dolphins/phins-news-engine/domain/publishing"
	"github.com/Mundo-Dolphins/phins-news-engine/domain/source"
)

var policy = publishing.FreshnessPolicy{
	HardNewsHours: 72,
	SocialHours:   24,
	AnalysisHours: 168,
	DefaultHours:  72,
}

func TestDecide(t *testing.T) {
	now := time.Date(2026, 7, 16, 12, 0, 0, 0, time.UTC)

	tests := []struct {
		name        string
		publishedAt time.Time
		contentType article.ContentType
		want        bool
	}{
		{name: "fresh hard news is accepted", publishedAt: now.Add(-10 * time.Hour), contentType: article.ContentTypeArticle, want: true},
		{name: "stale hard news is rejected", publishedAt: now.Add(-100 * time.Hour), contentType: article.ContentTypeArticle, want: false},
		{name: "social post older than 24h is stale", publishedAt: now.Add(-25 * time.Hour), contentType: article.ContentTypeSocialPost, want: false},
		{name: "social post within 24h is accepted", publishedAt: now.Add(-1 * time.Hour), contentType: article.ContentTypeSocialPost, want: true},
		{name: "video uses the longer analysis window", publishedAt: now.Add(-150 * time.Hour), contentType: article.ContentTypeVideo, want: true},
		{name: "unknown content type uses default window", publishedAt: now.Add(-80 * time.Hour), contentType: article.ContentTypeUnknown, want: false},
		{name: "future published_at is treated as fresh", publishedAt: now.Add(1 * time.Hour), contentType: article.ContentTypeArticle, want: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			a := article.Article{PublishedAt: tt.publishedAt, ContentType: tt.contentType}
			got := publishing.Decide(a, policy, now)
			if got != tt.want {
				t.Errorf("Decide() = %v, want %v", got, tt.want)
			}
		})
	}
}

// TestMaxAgeForPerSourceOverride covers the per-source window: it replaces
// the content-type table for the named source, it is not cut by the live-
// update rule, and every other source keeps its own window.
func TestMaxAgeForPerSourceOverride(t *testing.T) {
	social := func(t *testing.T, platform source.Type, id string) article.Article {
		t.Helper()
		src, err := source.NewID(platform, id)
		if err != nil {
			t.Fatalf("source.NewID(%q): %v", id, err)
		}
		return article.Article{
			Source:      source.Source{ID: src},
			ContentType: article.ContentTypeSocialPost,
		}
	}
	policy := publishing.FreshnessPolicy{
		HardNewsHours: 72, SocialHours: 3, AnalysisHours: 168, DefaultHours: 72,
		LiveUpdates: publishing.LiveUpdatePolicy{
			MaxAge:   90 * time.Minute,
			Patterns: []*regexp.Regexp{regexp.MustCompile(`(?i)\btouchdown\b`)},
		},
		PerSource: map[string]time.Duration{
			"reddit:reddit-exampleforum": 24 * time.Hour,
			"twitter:example_ignored":    0,
		},
	}

	widened := social(t, source.TypeReddit, "reddit-exampleforum")
	liveWidened := widened
	liveWidened.Title = "Touchdown!"
	zeroed := social(t, source.TypeTwitter, "example_ignored")
	untouched := social(t, source.TypeTwitter, "example_other")

	tests := []struct {
		name string
		a    article.Article
		want time.Duration
	}{
		{"override replaces the content-type window", widened, 24 * time.Hour},
		{"a zero override is ignored", zeroed, 3 * time.Hour},
		{"other sources keep their window", untouched, 3 * time.Hour},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := policy.MaxAgeFor(tt.a); got != tt.want {
				t.Errorf("MaxAgeFor() = %v, want %v", got, tt.want)
			}
		})
	}

	// A widened source keeps its window during a game too, even when the post
	// reads as live commentary; every other social post is cut to the live
	// window while the game is in progress.
	for _, tt := range []struct {
		name string
		a    article.Article
		want time.Duration
	}{
		{"widened source is not cut during a game", widened, 24 * time.Hour},
		{"widened source is not cut by a live pattern either", liveWidened, 24 * time.Hour},
		{"other social posts are still cut during a game", untouched, 90 * time.Minute},
		{"live commentary is still cut during a game", func() article.Article {
			live := social(t, source.TypeTwitter, "example_live")
			live.Title = "Touchdown!"
			return live
		}(), 90 * time.Minute},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := policy.MaxAgeDuringLiveGame(tt.a); got != tt.want {
				t.Errorf("MaxAgeDuringLiveGame() = %v, want %v", got, tt.want)
			}
		})
	}
}
