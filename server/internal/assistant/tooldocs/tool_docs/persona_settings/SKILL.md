---
summary: Inspect and update Persona settings, extensions, launchers, model bindings, tool_policy, hooks, mcp_sources, and standing authorizations.
shared_topics:
  - context-policy
  - read-pagination
  - standing-instructions
---

# `persona_settings`

Use `persona_settings` to inspect (`list`, `describe`, `get`), dry-run (`dry_run: true`), update (`set`, `add`, `remove`, `test`), or undo (`revert`) Persona settings in conversation.

## When to use

- Discovering setting domains (`action: "list"`) or domain keys (`action: "list", prefix: "assistant."`).
- Reading a key's exact schema, risk level, apply semantics, and current value (`action: "describe", key: "..."` — ALWAYS `describe` before changing!).
- Changing settings, extensions (`extension.<id>`), managed launchers (`launchers`), model bindings (`models.<use>`), `tool_policy`, `hooks`, `mcp_sources`, `lego_bundle`, `connections.a2a`, or `assistant.standing_authorizations` when the owner asks.
- Undoing a previous receipt-backed write (`action: "revert", value: "<revert_token>"`).
- For context limits, describe the target key and check its supported fields first. A supplied `context_policy` replaces that scope’s overrides for future starts. Send `{}` to restore inheritance.

## When NOT to use

- **Not for routines or timed follow-ups**: use `schedule_followup`, `schedule_update`, `schedule_cancel`, `list_followups`.
- **Not without `describe` first** on unfamiliar keys, `launchers`, `tool_policy`, `hooks`, `mcp_sources`, or `connections.a2a`.
- **Not to ask for or pass secrets in chat or tool arguments**: secrets are entered strictly on native owner cards.

## Common pitfalls

- Use `list(prefix="<domain>.")` → `describe(key)` → `get` or `set` with that key. Only `list` accepts paging. Use `dry_run: true` only where `describe` offers it.
- **Stop while a native owner card is pending** (for `sensitive` / `secret` keys, external connections, launcher gateways/keys, or widening policy/hooks).
- **Risk `self`** (Main's own model/launcher/computer) probes live before saving and auto-rolls back if the next turn fails.
- **Standing authorizations**: never invent a quote or widen a grant's scope; always `get` first and keep unchanged grants by ID.
- **Change only what the owner asked for.**
