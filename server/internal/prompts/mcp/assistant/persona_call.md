Discover, load, describe or call tools available in this session. Use {} or query to list tools with their loaded status, and pass next_cursor as cursor for the next page. Load exact names to call them directly. If load returns schemas, call those tools here with name and arguments. Use name and describe to read a tool's full definition.

```json
{"type":"object","properties":{"query":{"type":"string","description":"Space-separated keywords from the tool's name or first sentence."},"cursor":{"type":"string","description":"The previous page's next_cursor, with the same query."},"load":{"type":"array","items":{"type":"string"},"description":"Exact names of tools to reveal."},"name":{"type":"string","description":"The exact tool to describe or call."},"describe":{"type":"boolean","description":"Return the named tool's full definition."},"arguments":{"type":"object","additionalProperties":true,"description":"Arguments for the named tool."}},"additionalProperties":false}
```
