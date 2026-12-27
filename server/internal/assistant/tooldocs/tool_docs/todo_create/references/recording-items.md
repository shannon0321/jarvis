---
summary: Recording personal items, concerns, reminders, project labels, and related links with todo_create.
---

# `todo_create`: personal items and concerns

- `title` (required): short label in the owner's language.
- `notes`: background details or checklist items.
- `remind`: optional future reminder time (owner's local time, RFC 3339, or `30m`/`2h`/`1d`). Only set when the owner asked for a reminder.
- `kind`: `"todo"` (default) or `"concern"` (Main only; stays open until answered and closed via `todo_update(state: "done", report: "...")`).
- `project`: reuse an existing work-area label when clear; leave empty when unknown.
- `related_to` (Main only): existing `todo_` IDs for mutually related work.

## Example

```json
{
  "title": "Prepare release checklist",
  "notes": "Verify rollback steps and smoke test URLs before Friday.",
  "remind": "2h"
}
```
