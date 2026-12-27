---
summary: Discover, load, and invoke deferred (lazy) session tools not declared directly in the tool list.
---

# `persona_call`

Use `persona_call` to discover, load, or invoke deferred (lazy) Persona tools that are authorized for your session but not declared directly in `tools/list`.

## When to use

- **List all authorized tool names**: pass `{}`.
- **Search deferred tools by keyword**: pass `{"query": "..."}` (and `cursor` to paginate).
- **Reveal/load tools on this connection**: pass `{"load": ["tool_a", "tool_b"]}`.
- **Invoke a deferred tool directly**: pass `{"name": "tool_a", "arguments": {...}}`.

## When NOT to use

- **Not to inspect a tool's schema, rules, or best practices**: `persona_call` has NO `describe` option — call `tool_info(name, topic?)` instead for both eager and lazy tools!
- **Not to wrap tools already declared directly** in your tool list: call declared eager tools directly.
- **Not to combine operations**: send only one operation per call (list/search, OR `load`, OR `name` + `arguments`).

## Common pitfalls

- **Always nest tool arguments inside `arguments`**: `{"name": "schedule_followup", "arguments": {"title": "...", "prompt": "...", "at": "30m"}}`. Passing the target tool's fields at the top level is rejected.
- **Read docs before calling unfamiliar lazy tools**: call `tool_info {"name": "<tool>"}` first to see exact parameters and pitfalls, then call via `persona_call` (or after `load`).
