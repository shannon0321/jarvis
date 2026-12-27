---
summary: Exact JSON call shapes for listing, searching, loading, and invoking deferred tools with persona_call.
---

# `persona_call`: discovery, loading, and invocation

## Operations (choose exactly one per call)

1. **List all authorized tool names**:
   ```json
   {}
   ```
   *(If a catalog has too many tools for one 8 KB page, `sources` is returned so you can query by source prefix such as `{"query": "android"}`.)*
2. **Search by keyword** (paginated with `cursor` from `next_cursor`):
   ```json
   {"query": "schedule"}
   ```
3. **Load exact tool names** (exposes them directly on Claude/Codex or returns declarations on Antigravity):
   ```json
   {"load": ["watch_register", "watch_list"]}
   ```
4. **Invoke a deferred tool**:
   ```json
   {"name": "watch_list", "arguments": {}}
   ```

## Inspecting schemas and documentation

- Use `tool_info {"name": "<tool>"}` (and optional `"topic"`) instead of `persona_call` to inspect any tool's full JSON Schema, core guide, and reference topics.
- Calling `persona_call` with a `"describe"` field is rejected as an unknown parameter.
