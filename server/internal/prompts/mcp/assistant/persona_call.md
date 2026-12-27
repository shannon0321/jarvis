Discover, load, and call deferred (lazy) session tools not declared directly in your tool list. Pass {} to list all authorized tool names, {query} to search by keyword, {load: [name]} to expose tools on this connection, or {name, arguments: {...}} to invoke a tool (always put tool parameters inside arguments, never top-level). Use tool_info(name, topic?) to inspect any tool's full schema, core rules, or reference topics.

```json
{"type":"object","properties":{"query":{"type":"string","description":"Keywords matching name or summary."},"cursor":{"type":"string","description":"Previous next_cursor with same query."},"load":{"type":"array","items":{"type":"string"},"description":"Exact tool names to load."},"name":{"type":"string","description":"Exact tool name to call."},"arguments":{"type":"object","additionalProperties":true,"description":"Named tool's params go here, never top-level."}},"additionalProperties":false}
```
