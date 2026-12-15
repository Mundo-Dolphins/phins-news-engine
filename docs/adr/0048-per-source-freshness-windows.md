# ADR 0048: Per-source freshness windows

## Status

Accepted

## Context

The freshness gate ([ADR 0005](0005-article-lifecycle.md)) drops an article whose
`published_at` is older than the window of its content type. The windows are a
global table — `hard_news_hours`, `social_hours`, `analysis_hours`,
`default_hours` — and `social_hours` is deliberately short: it was cut from 6 to
3 because on game days a fifth of the social posts left the queue hours after
the game had ended.

That table assumes a high-volume feed. Twitter and Instagram post many times an
hour, so "social" there means "minutes old". A fan subreddit posts a handful of
times a day, and in the off-season its newest post is often 6-12 hours old by
the time the fetcher reads it: every post the source brings in is rejected as
`rejected_stale` and the source looks healthy while contributing nothing.
[ADR 0046](0046-reddit-listings-through-the-scraper-port.md) fixed the transport
and the source still published nothing.

Widening `social_hours` for everyone is not available either: it would publish
hours-old tweets and Instagram posts, which is exactly the noise the short
window exists to prevent.

## Decision

**A window per source, keyed by source id.** `freshness.per_source` maps a
source id to the maximum age in hours (`reddit:reddit-sprisotopes: 24`).
`publishing.FreshnessPolicy.PerSource` carries it and `MaxAgeFor` consults it
before the content-type table.

**The override is the whole window.** It replaces the content-type table *and*
the live-update shortening: a source the operator widened on purpose keeps its
window during a game, even when the post reads as live commentary. The live rule
exists to drop in-game chatter from the high-volume feeds, and silently cutting
an explicit per-source decision would make the setting unpredictable. Everything
else keeps behaving as before, including the unconditional-source extension in
the pipeline.

**Only positive values.** A zero or negative entry would expire every article of
that source, which is never what an operator means by widening it, so
`FreshnessConfig.Validate` rejects it, as it rejects a blank source id. Sources
absent from the map keep their content-type window.

**The key is the source id, not the platform.** The same platform can deserve
different treatment per feed, and the id is what every other editorial setting
(`classification.trusted_source_ids`, `sourcepolicy`, the injury-report
allow-list) already keys on.

## Consequences

- A low-volume source can contribute again without touching the windows tuned
  for the busy feeds.
- The widened source now competes on the other gates instead of dying at the
  freshness one: deduplication, clustering, the editorial classifier and the
  story-repeat guard all still apply, so a widened forum can still be noisy.
  The window is a permission to be considered, not a promise to publish.
- The setting is per deployment, so a host can widen a source its own catalog
  declares without the library shipping an opinion about which sources matter.