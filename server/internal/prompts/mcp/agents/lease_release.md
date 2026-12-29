Pass only lease_id (the returned id) to release your grant or queue entry.

```json
{"type":"object","properties":{"lease_id":{"type":"string"}},"required":["lease_id"],"additionalProperties":false}
```
