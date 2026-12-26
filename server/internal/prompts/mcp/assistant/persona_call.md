Find/load/call extra session tools: {} lists all names, query searches, load:[name] reveals, {name,describe:true} gets schema, {name,arguments:{...}} calls.

```json
{"type":"object","properties":{"query":{"type":"string","description":"Keywords matching name or summary."},"cursor":{"type":"string","description":"Previous next_cursor with same query."},"load":{"type":"array","items":{"type":"string"},"description":"Exact tool names to load."},"name":{"type":"string","description":"Exact tool name to describe/call."},"describe":{"type":"boolean","description":"Return full schema for name."},"arguments":{"type":"object","additionalProperties":true,"description":"Named tool's params go here, never top-level."}},"additionalProperties":false}
```
