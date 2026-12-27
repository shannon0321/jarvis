---
summary: Edit a to-do's metadata, hierarchy, supervision mode, done_when criteria, hub checks, or close unsupervised items/concerns.
shared_topics:
  - standing-instructions
  - supervision-model
---

# `todo_update`

Use `todo_update` to modify an existing to-do's title, notes, reminders, links, supervisor mode, `done_when` criteria, hub HTTP checks, or state (for unsupervised items/concerns).

## When to use

- Recording new owner directives or scope changes on an active to-do (`done_when` + `why`, or `notes`).
- Switching supervision between Main and Supervisor Agent (`supervisor: "agent" | "main" | "parent"`, Main only).
- Re-parenting (`part_of`), updating prerequisites (`after`), or linking related tasks (`related_to`).
- Closing a personal/unsupervised to-do (`state: "done"`) or a concern (`state: "done"` + `report`), reopening (`state: "open"`), or deleting when explicitly asked (`state: "deleted"`).

## When NOT to use

- **Not to accept or close supervised Agent tasks**: use `task_review(accept)` or `task_review(close)`.
- **Not to mix `state` with other edits**: `state` MUST be passed with `id` alone (plus `report` for a concern).

## Common pitfalls

- **`done_when` and `checks` require `why`**: pass the FULL `done_when` list (1–6 items, <=300 chars each) plus a 1-sentence `why` in the owner's language. Unchanged criteria preserve their evidence.
- **New irreversible effects**: when adding/rewording criteria, pass `effects` (`[]` if none); undeclared effects are refused unless the owner's message started the turn.
- **`notes` replaces the entire notes field**: read `todo_get(include_notes: true)` first so you do not overwrite existing context.
- **Do not use `todo_update` for `supervisor` inside `agent_send`**: `agent_send` with an existing `task.todo_id` omits `task.supervisor`; change supervision here instead.
