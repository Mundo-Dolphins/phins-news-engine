// Package compositefetcher composes every configured content source
// (website, rss, reddit, bluesky, twitter, instagram, youtube) into the
// single out.Fetcher the process uses, with per-source scheduling and
// bounded concurrency/fan-in backpressure.
package compositefetcher

import (
	"context"
	"fmt"
	"sort"
	"sync"
	"time"

	"github.com/Mundo-Dolphins/phins-news-engine/domain/article"
	appout "github.com/Mundo-Dolphins/phins-news-engine/ports/out"
)

// namedFetcher is the shape every per-platform fetcher package exposes.
type namedFetcher interface {
	Fetch(ctx context.Context) ([]article.Article, error)
}

// Source pairs one platform fetcher with its scheduling and limits.
type Source struct {
	Name             string
	Fetcher          namedFetcher
	Interval         time.Duration
	MaxItemsPerCycle int
}

// HealthPolicy tunes the operator alert for a source that keeps failing
// (ADR 0037's out.Alerter). A source is only as good as its last item: a
// platform that ends a transport (Reddit removed its RSS on 2026-11-13) leaves
// the source returning an error every cycle, which is invisible in the logs and
// silent in the pipeline.
type HealthPolicy struct {
	// AlertAfterErrors is how many consecutive failed fetches raise one
	// alert. Zero (the default) disables alerting.
	AlertAfterErrors int
}

// sourceHealth is one source's failure streak.
type sourceHealth struct {
	consecutiveErrors int
	alerted           bool
}

// Fetcher implements out.Fetcher, composing all configured sources with
// per-source scheduling and bounded concurrency/fan-in backpressure.
type Fetcher struct {
	sources           []Source
	globalConcurrency int
	fanInBuffer       int
	clock             appout.Clock
	logger            appout.Logger
	health            HealthPolicy
	alerter           appout.Alerter

	mu          sync.Mutex
	lastAttempt map[string]time.Time
	healthBySrc map[string]*sourceHealth
}

// New builds a ready Fetcher.
func New(sources []Source, globalConcurrency, fanInBuffer int, clock appout.Clock, logger appout.Logger) *Fetcher {
	return &Fetcher{
		sources:           sources,
		globalConcurrency: globalConcurrency,
		fanInBuffer:       fanInBuffer,
		clock:             clock,
		logger:            logger,
		lastAttempt:       make(map[string]time.Time),
		healthBySrc:       make(map[string]*sourceHealth),
	}
}

// SetHealth turns on the failure alert: after AlertAfterErrors consecutive
// failed fetches the source raises one out.Alert (severity critical, dedup key
// "fetcher:<source>", so the alerter's own window collapses the repeats) and
// the streak resets when the source succeeds again. A nil alerter or a zero
// policy leaves the Fetcher exactly as silent as before.
func (f *Fetcher) SetHealth(policy HealthPolicy, alerter appout.Alerter) {
	f.health = policy
	f.alerter = alerter
	if f.healthBySrc == nil {
		f.healthBySrc = make(map[string]*sourceHealth)
	}
}

var _ appout.Fetcher = (*Fetcher)(nil)

// Fetch runs every due source (per its own Interval) concurrently, bounded
// by globalConcurrency, fanning their results into a fanInBuffer-sized
// channel before combining and sorting them ascending by PublishedAt. A
// single source's failure is logged and skipped — it never aborts the
// others, and its lastAttempt still updates so it isn't retried faster
// than its own Interval.
func (f *Fetcher) Fetch(ctx context.Context) ([]article.Article, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	now := f.clock.Now()
	due := f.dueSources(now)

	results := make(chan []article.Article, f.fanInBuffer)
	sem := make(chan struct{}, f.globalConcurrency)
	var wg sync.WaitGroup

	for _, src := range due {
		wg.Add(1)
		go func(src Source) {
			defer wg.Done()

			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}

			items, err := src.Fetcher.Fetch(ctx)
			f.recordAttempt(src.Name, now)
			if alert := f.recordOutcome(src, err); alert != nil {
				f.raiseAlert(ctx, alert)
			}
			if err != nil {
				f.logger.Warn("compositefetcher: source fetch failed", "source", src.Name, "err", err.Error())
				return
			}
			if src.MaxItemsPerCycle > 0 && len(items) > src.MaxItemsPerCycle {
				f.logger.Info("compositefetcher: source truncated", "source", src.Name, "raw_count", len(items), "kept", src.MaxItemsPerCycle)
				items = items[:src.MaxItemsPerCycle]
			}
			f.logger.Info("compositefetcher: source fetched", "source", src.Name, "count", len(items))

			select {
			case results <- items:
			case <-ctx.Done():
			}
		}(src)
	}

	go func() {
		wg.Wait()
		close(results)
	}()

	var all []article.Article
	for items := range results {
		all = append(all, items...)
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	sort.Slice(all, func(i, j int) bool { return all[i].PublishedAt.Before(all[j].PublishedAt) })
	return all, nil
}

// dueSources returns the sources whose Interval has elapsed since their
// last attempt (or that have never been attempted).
func (f *Fetcher) dueSources(now time.Time) []Source {
	f.mu.Lock()
	defer f.mu.Unlock()
	due := make([]Source, 0, len(f.sources))
	for _, src := range f.sources {
		last, attempted := f.lastAttempt[src.Name]
		if !attempted || now.Sub(last) >= src.Interval {
			due = append(due, src)
		}
	}
	return due
}

// recordAttempt marks name as attempted at now, regardless of success.
func (f *Fetcher) recordAttempt(name string, now time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lastAttempt[name] = now
}

// recordOutcome updates the source's failure streak and returns the alert to
// send, or nil. The alert is built under the lock and delivered by the caller
// so a slow alerter never holds it.
func (f *Fetcher) recordOutcome(src Source, err error) *appout.Alert {
	if f.health.AlertAfterErrors <= 0 || f.alerter == nil {
		return nil
	}

	f.mu.Lock()
	defer f.mu.Unlock()

	h := f.healthBySrc[src.Name]
	if h == nil {
		h = &sourceHealth{}
		f.healthBySrc[src.Name] = h
	}
	if err == nil {
		h.consecutiveErrors = 0
		h.alerted = false
		return nil
	}
	h.consecutiveErrors++
	if h.alerted || h.consecutiveErrors < f.health.AlertAfterErrors {
		return nil
	}
	h.alerted = true
	return &appout.Alert{
		Source:   "fetcher",
		Severity: appout.AlertCritical,
		Title:    fmt.Sprintf("source %s failed %d fetches in a row", src.Name, h.consecutiveErrors),
		Details: fmt.Sprintf("last error: %s\ninterval: %s\nthe source is not contributing news until this is fixed",
			err.Error(), src.Interval),
		DedupKey: "fetcher:" + src.Name,
	}
}

// raiseAlert delivers an alert. A failed delivery is logged and ignored:
// alerting is never a reason to fail the cycle (ADR 0037).
func (f *Fetcher) raiseAlert(ctx context.Context, alert *appout.Alert) {
	if err := f.alerter.Alert(ctx, *alert); err != nil {
		f.logger.Error("compositefetcher: alert delivery failed", err, "source", alert.Source, "title", alert.Title)
		return
	}
	f.logger.Warn("compositefetcher: source alerted", "title", alert.Title)
}
