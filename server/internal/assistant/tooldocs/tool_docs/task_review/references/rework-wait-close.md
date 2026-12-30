---
summary: Rework round accounting, parking waits on external blockers or other to-dos, and closing tasks as cannot/unwanted.
---

# `task_review`: `rework`, `wait`, and `close`

Use rework on an accepted task to reopen it and send the correction to the original Agent.

## `rework`

- Give concrete, actionable defects in `rework.gaps` (1–6 items), the affected one-based `done_when` numbers in `rework.criteria`, and `rework.member` (session ID) when several Agents work on the task.
- Persona records the round before sending instructions to the worker. From the third consecutive round on a criterion, the result asks you to try a smaller piece, another Agent, or another model.
- After 10 rounds the next request records the gaps as a question for the conversation above or, for Main, the owner. Approval grants 10 more rounds on the same task.
- To approve from above, call `task_review(rework)` on that task with `approve_question` set to the exact key in the question and `gaps` for the next round. If the work meets the criteria, you can accept it directly.

## `wait`

- **Next progress check while Agents run**: `wait: {"in": "30m", "summary": "Check test run outcome"}`. `summary` is shown to the owner on the task page as your 1-sentence conclusion in their language (Agent messages are not shown there). A worker stop, fault, or question supersedes the check timer.
- **Parking on an external blocker** (PR review, CI, deploy, third party, payment): first look for a way that doesn't need them. Otherwise name the outside dependency with `label` (short tag), `summary` (what ends the wait), and optional `actor` and `link`:
  ```json
  {
    "todo_id": "todo_0123456789abcdef",
    "wait": {
      "in": "30m",
      "label": "Approval",
      "summary": "Waiting for database team to approve the index change",
      "actor": "Database team",
      "link": "https://example.com/pr/42"
    }
  }
  ```
- **Delivery pending**: when coding is finished but merge/deploy/payment is still pending, park with `wait` rather than accepting early, so the task stays visible until delivered.
- **Waiting on other to-dos**: pass `after: ["todo_..."]` with `in` and `summary`: the check comes as soon as every named to-do closes, or when `in` arrives. Only Main's also holds a task whose supervisor has an open question.
- **Refused on open questions** (except Main's `after`): resolve or escalate the open question instead.

## `close` (Main only)

- `outcome: "cannot"`: task proved impossible; `why` (1 sentence in owner's language) appears on the conclusion card.
- `outcome: "unwanted"`: duplicate or no longer wanted; closes the task, ends its Agents' turns and waiting cards. The Agents stay free for related work.
