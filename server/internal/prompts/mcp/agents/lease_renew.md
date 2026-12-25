Extend this session's held lease by its original TTL. If it has expired, acquire a fresh lease before using the resource again.

```json
{"type":"object","properties":{"lease_id":{"type":"string"}},"required":["lease_id"],"additionalProperties":false}
```
