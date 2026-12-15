# ADR 0046: Reddit listings through the scraper port

## Status

Accepted

## Context

The Reddit fetcher read `https://www.reddit.com/r/<sub>/<mode>.rss` with the
plain RSS client. Reddit ended those endpoints on 2026-11-13 (its changelog
"RSS feed support ending": a feed outside a community you moderate has no
replacement), and the same wave of changes closed the unauthenticated JSON
paths. From a self-hosted host the `.rss` endpoints answer HTTP 429 and then
HTTP 404 with an empty atom feed, `new.json` answers 403, and
`oauth.reddit.com` answers 403 without a token: the old fetcher fails every
cycle forever, and because a fetcher that fails is only a `Warn` line, the
source stopped contributing articles for weeks without anyone noticing.

The options Reddit itself leaves are an OAuth application (a registered client,
a review, 100 queries per minute, and a public-API closure that completes in
2027) or a Devvit app installed by a moderator of the subreddit, which a
subreddit this project does not moderate cannot provide. Fetching through a
residential proxy would break Reddit's own access rules.

What still works without credentials is the rendered listing page: a real
browser gets HTTP 200 with the page's `<shreddit-post>` custom elements.
Reading it is exactly what the Scraping Service exists for (ADR 0011's scraper
port, whose whole purpose is "never implement a local browser in the library").

## Decision

**Transport.** `reddit.ScraperFetcher` asks the scraper port for
`https://www.reddit.com/r/<sub>/<mode>/` with `Mode: ScrapeModeBrowser` and
`ForceRefresh: true` — a cached listing is a stale listing, and a post that
ages out of the page between two cycles is missed for good. The catalog picks
the transport per entry: `reddit.feeds[].transport: scraping_service` (the
rendered page) or `rss` (the retired endpoints, kept only for a host with a
mirror; empty means `rss`). The library ships no HTTP client for either: the
scraping happens behind the port.

**Contract.** Parsing reads `<shreddit-post>` *attributes* — `id`,
`post-title`, `author`, `created-timestamp`, `permalink`, `post-type` — and
never a CSS class name, so Reddit's styling changes do not break it. The
`id` attribute is Reddit's own `t3_...` fullname, the same value the old feed's
GUID held, so the deduplication history of an existing deployment keeps
working; without it the permalink's base36 id becomes `t3_<id>`. The body text
comes from the element carrying `property="schema:articleBody"`.

**Failure is failure.** A listing page with zero `<shreddit-post>` elements is
an error, not "nothing new": a renamed, private or throttled subreddit and a
markup change look identical, and both must reach the operator
([ADR 0047](0047-source-health-alerts.md)). `Fetch` keeps a per-subreddit
failure from aborting the other subreddits, but returns the joined error when
*every* feed failed, since the composite fetcher only counts a source as
failing when its fetcher says so.

**A render can come back empty.** The same URL, session and service can return
the page shell without a single post card once in a while — observed once in
three identical calls against the live service. That one outcome is retried (two
more attempts, paced a few seconds apart because the service keeps a per-domain
minimum delay); transport, rate-limit and auth errors are not retried, since
calling again seconds later does not fix them and the failure streak is what
alerts the operator. Without the retry an isolated blip silently costs a poll —
and at a 15-minute cadence, possibly a post.

**Media.** `post-type` (`image`, `gallery`, `crosspost`) decides whether the
card's picture is the post; a video card's poster frame is not. Originals
(`i.redd.it`) win over derivatives (`preview.redd.it`,
`external-preview.redd.it`), and a derivative is only used with its query
string — Reddit answers 403 to a bare preview URL. The result keeps the
`media_images` metadata shape the event handlers already read
(`[{"url","type"}]`).

## Consequences

- A host must provide an `out.Scraper`. An entry asking for
  `scraping_service` without one makes the category report the missing
  dependency, so the `fetch_sources.reddit.on_missing_dependency` policy
  decides: a local profile degrades, `test` and `production` are fatal.
- The Scraping Service must allow the host and rate it gently
  (`min_delay_seconds`, one concurrent request), because the page is fetched
  uncached every cycle.
- The listing shows only what the page shows (about 25 posts, newest first),
  so `max_age_hours` still matters and a long gap without the bot running is
  lost, exactly as it was with the feed.
- Reddit can still break this: it is an undocumented page, not an API. What
  changed is that breaking it now produces an alert instead of silence, and
  that the fix is one parser function instead of a new transport.
- The retry turns an intermittent empty render into a slower cycle rather than a
  failed one; a subreddit that stays empty keeps failing, and keeps alerting.