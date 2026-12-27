---
summary: List open/done to-dos, concerns, and pending plans with filters, sorting, and owner-action triage.
shared_topics:
  - standing-instructions
---

# `todo_list`

Use `todo_list` to search and list to-dos, concerns, and pending plans. Defaults to open items with pinned work first.

## When to use

- Finding an existing to-do or parent goal (`part_of`) before creating or planning new work.
- Checking what currently needs the owner (`needs_owner: true`), open concerns (`kind: "concern"`), or recent completions (`status: "done"`, `sort: "done"`, `since: "7d"`).

## When NOT to use

- **Not to read full criteria, evidence, or linked Agents**: call `todo_get(id)`.
- **Not to find running coding Agents or check `reuse=`**: call `agents_list`.

## Common pitfalls

- **Omit `with_agents` when searching for a user's existing item**: `with_agents: true` hides personal items without Agents; `with_agents: false` hides delegated tasks.
- **Pending plans (`plan_...`)**: appear in `todo_list` and can be withdrawn with `task_review(close)`.
- **Large lists**: pass `cursor` from the previous page's last line to paginate; set `include_notes: true` only when you need excerpts.
