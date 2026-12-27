---
summary: Editing done_when criteria, effects, hub HTTP checks, supervisor switching, and closing concerns with todo_update.
---

# `todo_update`: criteria, hub checks, supervision, and state transitions

## Criteria and hub HTTP checks

- `done_when`: full replacement list of 1–6 checkable results (<=300 chars each). Always pair with `why` (one sentence in the owner's language).
- `effects`: pair with `done_when` when adding or rewording criteria to declare any newly introduced irreversible actions (`[]` for none).
- `checks`: attach hub-run checks by 1-based criterion index after the edit (`[{"criterion": 1, "kind": "http", "arg": "https://example.com/health 200 ok"}]`). Always pair with `why`. Checks run automatically when the task enters pending review; a failing check records `not_met` with its error.

## Hierarchy and supervision (Main only for `supervisor` and `related_to`)

- `supervisor`: `"agent"` (attach/share Supervisor Agent), `"main"` (Main takes over; immediately check delivered subtasks listed in the reply), or `"parent"` (inherit parent choice). Switching never restarts running Agents.
- `part_of`: parent `todo_` ID (`goal → group → task`); `""` detaches.
- `after`: replaces prerequisite `todo_` IDs; `[]` clears.
- `related_to`: replaces related `todo_` IDs (up to 32); `[]` clears.

## State changes (`id` + `state` only)

- `state: "done"`: closes an unsupervised/personal to-do; for a concern, also pass `report` with the exact outcome told to the owner.
- `state: "open"`: reopens a closed item.
- `state: "deleted"`: deletes only when the owner explicitly asks.
