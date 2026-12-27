---
summary: Filtering by status, with_agents, kind, needs_owner, time ranges, and pagination in todo_list.
---

# `todo_list`: filters, sorting, and views

- `status`: `"open"` (default), `"done"`, or `"all"`.
- `with_agents`: omit to include both personal to-dos and Agent-backed tasks; `true` for Agent-backed tasks only; `false` for personal items only.
- `kind`: `"todo"` or `"concern"` (owner-raised open questions awaiting a reported outcome); omit for both.
- `needs_owner`: `true` returns only items where the next move belongs to the owner (pending decision, waiting card, held delivery, failed start, unrecoverable interruption, or personal to-do).
- `query`: matches title, notes, or pending `plan_` ID.
- `since` + `sort`: `sort` is `"default"` (open first, pins, newest created), `"updated"`, `"created"`, or `"done"`. `since` filters by `sort`'s timestamp (`updated` by default) using RFC 3339, `YYYY-MM-DD`, or relative `24h`, `7d`, `2w`.
- `limit` (default 50, max 200) and `cursor` (from the last line of the prior page).

## Example

Find open items that need owner attention or match a keyword:

```json
{"status": "open", "needs_owner": true, "limit": 20}
```
