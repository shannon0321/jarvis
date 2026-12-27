---
summary: Inspect one to-do's full brief, numbered done_when criteria, linked Agents, evidence, reports, and state_version.
shared_topics:
  - supervision-model
  - read-pagination
---

# `todo_get`

Use `todo_get` to inspect the authoritative state of one to-do before reviewing, updating criteria, or answering status questions.

## When to use

- Checking a to-do's current 1-based `done_when` criteria, `criterion_evidence`, linked Agents, `open_question`, and supervision state before calling `task_review` or `todo_update`.
- Answering "How is X coming along?" without interrupting running Agents.
- Checking `state_version` incrementally on repeat checks.

## When NOT to use

- **Not to search across multiple to-dos**: use `todo_list`.
- **Not to read an Agent's live conversation turns**: use `agent_read(session_id)`.

## Common pitfalls

- **Always re-read `todo_get` after a specification change**: criterion numbers shift when criteria are added/removed, and `task_review` refuses stale numbers.
- **Keep reads lean**: echo `state_version` to fetch only changes; pass `brief: true`, `criterion: N`, or opt-in flags (`include_notes`, `include_evidence`, `include_reports`, `include_related_history`) rather than pulling full blobs unnecessarily.
- **Saved repositories on a to-do are references only**: never infer a machine or checkout path from them without verifying.
