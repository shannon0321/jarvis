Pass only lease_id (the returned id) to renew your held lease for its original TTL. Acquire again after expiry.

```json
{"type":"object","properties":{"lease_id":{"type":"string"}},"required":["lease_id"],"additionalProperties":false}
```
