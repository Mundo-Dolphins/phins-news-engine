# ADR 0045: events.defaults — shared config block for event handlers

## Status

Accepted

## Context

`events.<name>.config` is a free-form block the engine passes through to the
handler ([ADR 0033](0033-event-handlers.md),
[ADR 0038](0038-timed-event-handlers.md)), so the engine knows none of its
keys. Hosts build a family of handlers around one shared workflow — drafted
content reviewed in a private Telegram chat by a rotation of LLM servers —
and repeat the same block (mode, review chat, provider rotation, park
minutes, review hours, schedule file) verbatim in every one of the handler's
entries. Changing the rotation then means editing the list in every handler,
and a handler enabled without a complete copy of the block fails at start-up
with a per-key error the operator must assemble from the other handlers.

## Decision

`config.Load` accepts one reserved entry, `events.defaults`, whose `config`
block is a template for every handler's own `config`. After decoding, before
validation, the engine:

- **Merges** `defaults.config` under each handler's `config`. The handler's
  own keys win; two values that are both maps merge recursively (a handler
  that sets only `review.chat_id` inherits the defaults' `review.user_id`);
  lists and scalars replace wholesale (a handler that sets `providers`
  replaces the defaults' rotation, no per-entry merge).
- **Removes** the `defaults` entry from the loaded `Config.Events`, so the
  dispatcher, the timed-event runner and every other consumer never see a
  handler named "defaults" and never log "events settings name a handler
  that is not registered" for it.
- **Rejects** `defaults.enabled: true` with a load error: handlers stay
  enabled explicitly, one entry at a time. `enabled: false` and an absent
  config block are accepted and simply merge nothing.

The merge is value-generic over `map[string]any`; it reuses no handler
semantics and adds no new key to any handler's block. The config-file editor
([ADR 0044](0044-config-file-editor.md)) is unaffected: it edits the file's
node tree directly, so a `defaults` block survives edits of other leaves,
and its candidate validation already runs `config.Load`, which merges.

## Consequences

A host with no `defaults` entry loads exactly as before (the merge is a
no-op). A handler that sets nothing inherits the whole defaults block; a
handler that sets a key overrides just that key. The defaults block is not
visible in the loaded `Config` — consumers of `Config.Events` (the
dispatcher, the bot's per-handler constructors, the tools CLI) see merged
config only, so no host code changes when the feature is adopted. The
template lives next to the handlers it feeds, and the only new failure mode
is the deliberate rejection of `defaults.enabled: true`.
