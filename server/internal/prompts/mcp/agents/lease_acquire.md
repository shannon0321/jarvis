Acquire a named key for shared reading or exclusive writing. Use it only when held. If state is waiting, end the turn until grant or timeout. Use the returned id as lease_id for renewal or release.

```json
{"type":"object","properties":{"key":{"type":"string","description":"The exact resource name shared by its users."},"mode":{"type":"string","enum":["shared","exclusive"]},"ttl_seconds":{"type":"integer","minimum":1,"maximum":604800},"wait_seconds":{"type":"integer","minimum":1,"maximum":604800}},"required":["key","mode"],"additionalProperties":false}
```
