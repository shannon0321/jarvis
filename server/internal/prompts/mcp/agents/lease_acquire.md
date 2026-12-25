Request a named resource for concurrent reading or exclusive writing. Use it once held. If queued, finish the turn so Persona can resume this session after the grant or deadline. Renew a held lease before its TTL expires.

```json
{"type":"object","properties":{"key":{"type":"string","description":"The exact resource name shared by its users."},"mode":{"type":"string","enum":["shared","exclusive"]},"ttl_seconds":{"type":"integer","minimum":1,"maximum":604800},"wait_seconds":{"type":"integer","minimum":1,"maximum":604800}},"required":["key","mode"],"additionalProperties":false}
```
