---
summary: Configuring tool_policy, lifecycle hooks, mcp_sources, and lego_bundle with dry_run and owner cards.
---

# `persona_settings`: `tool_policy`, `hooks`, `mcp_sources`, and `lego_bundle`

Always call `persona_settings` with `action: "describe"` on the specific key (`tool_policy`, `hooks`, `mcp_sources`, `lego_bundle`, `connections.a2a`) before editing it so you see the exact live schema and examples.

Untainted Main in `bypassPermissions` applies all four settings directly, including widening changes and existing secret references. New secret values require masked input. On untrusted turns every write needs the owner. Check `requires_approval` in the preview and keep the `revert_token` after saving.

## `tool_policy`

- Controls which Persona tools each role/kind (`main`, `assistant`, `scheduled`, `supervisor`, `worker`, `guest`, plus derived roles) may call (`allow`/`deny`), declare up front (`eager`/`lazy`), or require owner confirmation (`ask`/`allow_exec`).
- `set` takes the complete document (`{"version": 1, "roles": {...}}`). Always run `dry_run: true` first to inspect role diffs, eager byte weights, and approval requirements.
- In lower modes on trusted turns, narrowing applies directly and widening requires approval.

## `hooks`

- Lifecycle rules that deny/ask about tool calls, run commands, or post webhooks.
- `set` takes one rule or `{"version": 1, "hooks": [...]}`; `remove` takes `id`.
- `dry_run: true` with an `invocation` simulates matching without executing anything.
- An `InboxReceived` observer can report `consumes_inbox_items` even when `requires_approval` is false. Re-setting a breaker-paused rule resumes it.

## `mcp_sources` and `lego_bundle`

- `mcp_sources` registers custom stdio, script, or streamable-http MCP servers (and built-in capabilities such as Android). Use `probe` on a verified untainted Main owner turn to inspect raw vs wire names before writing `tool_policy`; use `reload` to refresh an idle approved source.
- `lego_bundle` applies `mcp_sources`, `tool_policy`, and `hooks` together atomically; run `dry_run: true` first.
