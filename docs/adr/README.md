# Architecture decision records

Short records of the decisions that shape the engine. Each one states the
context, the decision and its consequences as they apply to the library
today.

| ADR | Decision |
|---|---|
| [0001](0001-hexagonal-architecture.md) | Ports and adapters |
| [0003](0003-sqlite-primary-storage.md) | SQLite as the only datastore |
| [0005](0005-article-lifecycle.md) | Article lifecycle: one status plus an event history |
| [0007](0007-transactional-outbox.md) | Transactional outbox for publication |
| [0009](0009-cascading-deduplication.md) | Cascading deduplication |
| [0011](0011-scraper-port.md) | The scraper port |
| [0013](0013-incremental-event-clustering.md) | Incremental event clustering |
| [0021](0021-channel-history-client-port.md) | Channel-history client port |
| [0030](0030-outbox-delivery-guarantee.md) | Outbox delivery guarantee for sends with an unknown outcome |
| [0031](0031-multi-destination-outbox.md) | Multi-destination outbox (Telegram and Bluesky) |
| [0032](0032-message-payload.md) | Message payload on the outbox (text and images) |
| [0033](0033-event-handlers.md) | Event handlers: plugins that run before deduplication |
| [0034](0034-event-claims.md) | Event claims: transactional idempotency store for handlers |
| [0035](0035-bluesky-publisher.md) | Bluesky publisher: write client and reconciliation |
| [0036](0036-media-store.md) | Media store: safe image download with retention |
| [0037](0037-operator-alerts.md) | Operator alerts: handler and destination failures to Telegram |
| [0038](0038-timed-event-handlers.md) | Timed event handlers: run a handler at a scheduled instant |
| [0039](0039-admin-panel.md) | Admin panel: REST, MCP and web UI over operator actions |
| [0040](0040-bluesky-threads.md) | Bluesky threads: multi-part payloads, progress and resume |
| [0041](0041-background-tasks-and-telegram-updates.md) | Background tasks with signals and a Telegram update poller |
| [0042](0042-timed-event-deadlines-and-close.md) | Timed event deadlines (`Until`) and closing an event without publishing |
| [0043](0043-timed-events-enqueue-tasks.md) | Timed event handlers can enqueue background tasks |
| [0044](0044-config-file-editor.md) | Config file editor: comment-preserving surgical YAML edits from the panel |
| [0045](0045-events-defaults.md) | events.defaults: shared config block merged under every event handler's config |
| [0046](0046-reddit-listings-through-the-scraper-port.md) | Reddit listings through the scraper port after the `.rss` endpoints ended |
| [0047](0047-source-health-alerts.md) | A source that keeps failing raises an operator alert |
| [0048](0048-per-source-freshness-windows.md) | `freshness.per_source`: a window per source id for low-volume feeds |

The numbering has gaps. The engine was extracted from a larger project
whose other records cover operations and deployment-specific choices and
are not published. Code comments that cite an ADR number missing from this
list refer to one of those records; the behaviour they describe is
documented in the code itself and in the guides under `docs`.
