---
summary: Report task completion, blockers, questions, or progress to your supervisor (300-char text cap; proofs go in criteria/evidence).
shared_topics:
  - supervision-model
---

# `report_to_supervisor`

Use `report_to_supervisor` to deliver structured status to your supervisor: Workers report to their Supervisor/Main (`done`, `blocked`, `question`, `progress`); Supervisors wake Main (`blocked`, `question`) or log silent progress (`progress`).

## When to use

- **Workers**: when finishing (`done` with per-criterion `criteria` and `evidence`), stuck on a failure/missing prerequisite (`blocked`), needing an owner/supervisor decision (`question`), or logging a milestone (`progress`).
- **Supervisors**: waking Main on an unresolvable blocker (`blocked`) or owner/Main decision (`question`) for one `todo_id`, or recording silent notes (`progress`, which logs without waking Main).

## When NOT to use

- **Not to forward a worker's waiting card**: Supervisors can ask Main about a held card via `ask_escalate` and still own its answer.
- **Not to wait on prose alone for a decision**: use `kind: "question"` for your direct supervisor, then stop and wait for the answer.
- **Not to put long logs in `text`**: `text` has a hard 300-character limit — put command outputs, commit SHAs, links, and paths in `criteria[].evidence` and `evidence[]`.

## Common pitfalls

- **Hard 300-character limit on `text`**: keep `text` to crisp bullet points.
- **Criterion states (`met` | `not_met` | `pending`)**: never pass `"removed"` as a state (mention dropped specs only in prose); `met` and `not_met` require non-empty `evidence`.
- **Handoff reviews**: always include the full commit SHA you inspected in `text` or `evidence`.
- **Supervisors after `blocked`/`question`**: leave that `todo_id` for Main's reply — do not call `task_review(wait)`.
- **`progress` is silent for Supervisors**: it never wakes Main; use `blocked` or `question` if Main must act.
