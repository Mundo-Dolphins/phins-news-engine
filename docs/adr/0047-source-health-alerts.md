# ADR 0047: Source health alerts

## Status

Accepted

## Context

[ADR 0037](0037-operator-alerts.md) gave the pipeline an `out.Alerter` and used
it where the pipeline knows it lost something: an outbox row it could not
deliver, an event whose deadline passed. Ingestion has no such signal. A source
that stops working — its platform retired the endpoint, its credentials expired,
its page moved — fails inside `compositefetcher`'s goroutine, which logs one
`Warn` line per cycle and carries on. The bot runs unattended on a
self-hosted host, so the only evidence was a log nobody reads: the Reddit
source had been returning HTTP 429/404 for weeks while the pipeline reported
itself healthy.

"Alert when a source returns no items" is not the answer: a quiet source is
legitimately empty, and an alert per empty cycle would be noise that trains the
operator to ignore alerts.

## Decision

**The streak, not the emptiness.** `compositefetcher.Fetcher` keeps a
consecutive-failure count per source. `SetHealth(HealthPolicy{AlertAfterErrors},
alerter)` turns it on; at the threshold the fetcher raises one `out.Alert`
(source `fetcher`, severity critical, details carrying the last error and the
source's interval) and stops raising until the source succeeds again, so a
week of failures is one message, not a thousand. The alerter's own dedup window
([ADR 0037](0037-operator-alerts.md)) collapses the repeats on top of that.

**Zero stays silent.** `AlertAfterErrors` defaults to `0` (no policy, no
alerter) and the fetcher behaves exactly as before; the setting lives in
`fetch.source_health.alert_after_errors`. A host that supplies its own alerter
through `fetcherwiring.Extensions.Alerts` keeps it, and the engine otherwise
passes the alerter it already builds for the outbox, so the setting works
without host cooperation.

**A delivered alert is never a fetch failure.** A failed delivery is logged and
dropped: alerting is a side channel, and making it able to break a cycle would
invert its purpose.

**Fetchers report their own failures.** The composite fetcher only sees what its
sources return, so a fetcher that swallows a per-entry error hides it. The
reddit scraper fetcher therefore returns the joined error when every entry
failed ([ADR 0046](0046-reddit-listings-through-the-scraper-port.md)) while
still returning the partial results when some entries worked.

## Consequences

- Every category benefits from the same mechanism; nothing here is Reddit
  specific.
- A source that fails intermittently (below the threshold) is still silent.
  The threshold is per consecutive failure, so the interval matters: a 10 minute
  source at `6` alerts after an hour of failure.
- The state is in memory: a restart resets the streak, which can repeat one
  alert at most per dedup window, exactly as the outbox alert already does.
- Cycle logs still carry the per-source `Warn`; the alert is the escalation, not
  the record.