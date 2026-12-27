---
summary: Configuring tool_policy, lifecycle hooks, mcp_sources, and lego_bundle with dry_run and owner cards.
---

# `persona_settings`: `tool_policy`, `hooks`, `mcp_sources`, and `lego_bundle`

Always call `persona_settings` with `action: "describe"` on the specific key (`tool_policy`, `hooks`, `mcp_sources`, `lego_bundle`, `connections.a2a`) before editing it so you see the exact live schema and examples.

## `tool_policy`

- Controls which Persona tools each role/kind (`main`, `assistant`, `scheduled`, `supervisor`, `worker`, `guest`, plus derived roles) may call (`allow`/`deny`), declare up front (`eager`/`lazy`), or require owner confirmation (`ask`/`allow_exec`).
- `set` takes the complete document (`{"version": 1, "roles": {...}}`). Always run `dry_run: true` first to inspect role diffs, eager byte weights, and approval requirements.
- Narrowing-only edits save immediately with a `revert_token`; any widening edit waits on an owner card while the active policy stays in force.

## `hooks`

- Lifecycle rules that deny/ask about tool calls, run commands, or post webhooks.
- `set` takes one rule or `{"version": 1, "hooks": [...]}`; `remove` takes `id`.
- `dry_run: true` with an `invocation` simulates matching without executing anything.
- Purely restrictive rules (deny/ask) save immediately; rules that execute commands, send outbound traffic, rewrite args, inject text, weaken guards, or interpose on owner-Agent controls wait on an owner card. Re-setting a breaker-paused rule resumes it.

## `mcp_sources` and `lego_bundle`

- `mcp_sources` registers custom stdio, script, or streamable-http MCP servers (and built-in capabilities such as Android). Use `probe` on a verified untainted Main owner turn to inspect raw vs wire names before writing `tool_policy`; use `reload` to refresh an idle approved source.
- `lego_bundle` applies `mcp_sources`, `tool_policy`, and `hooks` together atomically; run `dry_run: true` first.
