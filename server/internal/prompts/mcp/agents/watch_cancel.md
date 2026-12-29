Pass only watch_id (the id from watch_register or watch_list) to cancel your pending watch without a wake.

```json
{"type":"object","properties":{"watch_id":{"type":"string"}},"required":["watch_id"],"additionalProperties":false}
```
