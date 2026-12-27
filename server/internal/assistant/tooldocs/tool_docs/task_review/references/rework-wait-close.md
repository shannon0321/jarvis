---
summary: Rework round accounting, parking waits on external blockers or other to-dos, and closing tasks as cannot/unwanted.
---

# `task_review`: `rework`, `wait`, and `close`

## `rework`

- `rework.gaps` (1–6 items): concrete, actionable defects the Agent must fix; pass `rework.member` (session ID) when a to-do has multiple Agents.
- Round kinds tracked by Persona:
  - `external_input`: owner input arrived this turn (does not count as stalled).
  - `substantive_new`: at least one criterion moved to `met` since the previous rework (resets stalled count).
  - `repeated_error`: stalled round. A 3rd stalled round or any round past 10 total is refused — accept if remaining items are minor nitpicks, close, or ask the owner.
- Recording `rework` updates the ledger once all Agents have stopped; send the rework prompt to the Agent via `agent_send` (or start a replacement with `task_plan(todo_id)`).

## `wait`

- **Next progress check while Agents run**: `wait: {"in": "30m", "summary": "Check test run outcome"}`. `summary` is shown to the owner on the task page as your 1-sentence conclusion in their language (Agent messages are not shown there). A worker stop, fault, or question supersedes the check timer.
- **Parking on an external blocker** (PR review, CI, deploy, third party, payment): name the outside dependency with `label` (short tag), `summary` (what ends the wait), and optional `actor` and `link`:
  ```json
  {
    "todo_id": "todo_0123456789abcdef",
    "wait": {
      "in": "1d",
      "label": "Approval",
      "summary": "Waiting for database team to approve the index change",
      "actor": "Database team",
      "link": "https://example.com/pr/42"
    }
  }
  ```
- **Delivery pending**: when coding is finished but merge/deploy/payment is still pending, park with `wait` rather than accepting early, so the task stays visible until delivered.
- **Waiting on other to-dos (Main only)**: pass `after: ["todo_..."]` with `in` and `summary` (also holds a task whose supervisor has an open question until every named to-do closes or `in` arrives).
- **Refused on open questions** (except Main's `after`): resolve or escalate the open question instead.

## `close` (Main only)

- `outcome: "cannot"`: task proved impossible; `why` (1 sentence in owner's language) appears on the conclusion card.
- `outcome: "unwanted"`: duplicate or no longer wanted; closes the task, stops and archives its Agents (recoverable via `agent_archive(restore: true)`), and clears waiting cards.
