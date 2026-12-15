// adapters/outbound/compositefetcher/health_test.go
package compositefetcher_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Mundo-Dolphins/phins-news-engine/adapters/outbound/compositefetcher"
	"github.com/Mundo-Dolphins/phins-news-engine/domain/article"
	appout "github.com/Mundo-Dolphins/phins-news-engine/ports/out"
)

// recordingAlerter collects the alerts the fetcher raises.
type recordingAlerter struct {
	mu     sync.Mutex
	alerts []appout.Alert
	err    error
}

func (a *recordingAlerter) Alert(_ context.Context, alert appout.Alert) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.alerts = append(a.alerts, alert)
	return a.err
}

func (a *recordingAlerter) count() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.alerts)
}

// runCycles calls Fetch alertAfter times, advancing the clock past the source's
// interval so every call is due.
func runCycles(t *testing.T, f *compositefetcher.Fetcher, clock *fakeClock, times int) {
	t.Helper()
	for i := 0; i < times; i++ {
		if _, err := f.Fetch(context.Background()); err != nil {
			t.Fatalf("Fetch() #%d error = %v", i, err)
		}
		clock.now = clock.now.Add(time.Second)
	}
}

func TestHealth_AlertsAfterConsecutiveFailures(t *testing.T) {
	clock := &fakeClock{now: time.Now()}
	ff := &fakeFetcher{err: errors.New("HTTP 429")}
	alerter := &recordingAlerter{}

	f := compositefetcher.New([]compositefetcher.Source{
		{Name: "reddit:example", Fetcher: ff, Interval: time.Millisecond, MaxItemsPerCycle: 10},
	}, 4, 8, clock, noopLogger{})
	f.SetHealth(compositefetcher.HealthPolicy{AlertAfterErrors: 3}, alerter)

	runCycles(t, f, clock, 1)
	runCycles(t, f, clock, 1)
	if alerter.count() != 0 {
		t.Fatalf("alerts after 2 failures = %d, want 0", alerter.count())
	}

	runCycles(t, f, clock, 1)
	if alerter.count() != 1 {
		t.Fatalf("alerts after 3 failures = %d, want 1", alerter.count())
	}
	got := alerter.alerts[0]
	if got.Source != "fetcher" || got.Severity != appout.AlertCritical {
		t.Errorf("alert = %+v, want a critical fetcher alert", got)
	}
	if got.DedupKey != "fetcher:reddit:example" {
		t.Errorf("DedupKey = %q", got.DedupKey)
	}
	if !strings.Contains(got.Title, "reddit:example") || !strings.Contains(got.Details, "HTTP 429") {
		t.Errorf("alert = %+v, want the source and its last error", got)
	}

	// The streak keeps growing, but the alert is raised once per streak.
	runCycles(t, f, clock, 5)
	if alerter.count() != 1 {
		t.Errorf("alerts after 8 failures = %d, want still 1", alerter.count())
	}
}

func TestHealth_SuccessResetsTheStreak(t *testing.T) {
	clock := &fakeClock{now: time.Now()}
	ff := &fakeFetcher{err: errors.New("HTTP 429")}
	alerter := &recordingAlerter{}

	f := compositefetcher.New([]compositefetcher.Source{
		{Name: "reddit:example", Fetcher: ff, Interval: time.Millisecond, MaxItemsPerCycle: 10},
	}, 4, 8, clock, noopLogger{})
	f.SetHealth(compositefetcher.HealthPolicy{AlertAfterErrors: 2}, alerter)

	runCycles(t, f, clock, 1) // 1 failure
	clock.now = clock.now.Add(time.Second)
	ff.mu.Lock()
	ff.err = nil // recovers, then fails again
	ff.mu.Unlock()
	runCycles(t, f, clock, 1) // success: the streak resets
	clock.now = clock.now.Add(time.Second)
	ff.mu.Lock()
	ff.err = errors.New("HTTP 429")
	ff.mu.Unlock()
	runCycles(t, f, clock, 2) // failures again: the streak starts from 1
	if alerter.count() != 1 {
		t.Fatalf("alerts = %d, want exactly the second streak's alert", alerter.count())
	}
	if !strings.Contains(alerter.alerts[0].Title, "2 fetches") {
		t.Errorf("Title = %q, want the post-recovery streak of 2", alerter.alerts[0].Title)
	}
}

func TestHealth_DisabledByDefaultStaysSilent(t *testing.T) {
	clock := &fakeClock{now: time.Now()}
	ff := &fakeFetcher{err: errors.New("HTTP 429")}
	alerter := &recordingAlerter{}

	// No SetHealth call: the composite fetcher behaves exactly as before.
	f := compositefetcher.New([]compositefetcher.Source{
		{Name: "reddit:example", Fetcher: ff, Interval: time.Millisecond, MaxItemsPerCycle: 10},
	}, 4, 8, clock, noopLogger{})

	runCycles(t, f, clock, 5)
	if alerter.count() != 0 {
		t.Errorf("alerts = %d, want 0 without a health policy", alerter.count())
	}
}

func TestHealth_AlertDeliveryFailureIsNotFatal(t *testing.T) {
	clock := &fakeClock{now: time.Now()}
	ff := &fakeFetcher{err: errors.New("HTTP 429")}
	alerter := &recordingAlerter{err: errors.New("telegram down")}

	f := compositefetcher.New([]compositefetcher.Source{
		{Name: "reddit:example", Fetcher: ff, Interval: time.Millisecond, MaxItemsPerCycle: 10},
	}, 4, 8, clock, noopLogger{})
	f.SetHealth(compositefetcher.HealthPolicy{AlertAfterErrors: 1}, alerter)

	runCycles(t, f, clock, 2)
	if alerter.count() != 1 {
		t.Errorf("alerts = %d, want 1 attempt", alerter.count())
	}
}

func TestHealth_AlertsWithNoAlerterAreSilent(t *testing.T) {
	clock := &fakeClock{now: time.Now()}
	ff := &fakeFetcher{items: []article.Article{{Title: "x"}}}
	f := compositefetcher.New([]compositefetcher.Source{
		{Name: "reddit:example", Fetcher: ff, Interval: time.Millisecond, MaxItemsPerCycle: 10},
	}, 4, 8, clock, noopLogger{})
	f.SetHealth(compositefetcher.HealthPolicy{AlertAfterErrors: 1}, nil)

	if _, err := f.Fetch(context.Background()); err != nil {
		t.Fatalf("Fetch() error = %v", err)
	}
}
