---
summary: Record a personal to-do item or an open owner concern without starting an Agent.
shared_topics:
  - standing-instructions
---

# `todo_create`

Use `todo_create` to save a personal to-do item or (in Main) an open owner concern that needs tracking and reporting back.

## When to use

- The owner asks to record a personal to-do ("add preparing the checklist to my to-dos") — record it and stop.
- Main needs to track an owner-raised open question until answered (`kind: "concern"`).

## When NOT to use

- **Not to delegate work to an Agent**: use `task_plan` (which creates and links the task to-do automatically, or attaches via `part_of` to an existing personal to-do).
- **Not to schedule recurring patrols or timed conversation wakes**: use `schedule_followup`.
- **Not to save lasting behavioral rules or durable facts**: use `knowledge_create` / `knowledge_patch`.

## Common pitfalls

- **Check for duplicates first** with `todo_list` (omitting `with_agents`) when the owner refers to an existing item.
- **Set `remind` only when asked**, in the owner's timezone, RFC 3339, or relative (`30m`, `2h`, `1d`).
- **Keep `title` short** in the owner's language; put details in `notes`. Reuse an existing `project` label only when clear.
- **Concerns (`kind: "concern"`, Main only)**: close later with `todo_update(id, state: "done", report: "<outcome told to owner>")`.
