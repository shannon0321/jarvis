---
summary: Register an asynchronous condition watcher (event, process, file, http, command, webhook) so Persona wakes you instead of polling.
---

# `watch_register`

Use `watch_register` to let Persona's deterministic control plane wait for a condition (an Agent session or to-do state transition, PID exit, file change, HTTP response, approved read-only command, or one-time webhook) and wake your session once on match, change, or timeout.

## When to use

- Waiting for another Agent session or to-do to reach a target state (`kind: "event"`, `subject: "session_id" | "todo_id" | "lease_id"`).
- Waiting for a background PID (`kind: "process"`), workspace file/log (`kind: "file"`), HTTP endpoint (`kind: "http"`), read-only node command (`kind: "command"`), or external callback (`kind: "webhook"`).
- Replacing sleep loops or LLM polling in standing monitors and multi-stage workflows.

## When NOT to use

- **Not for timed calendar/cron routines**: use `schedule_followup`.
- **Not to wait on your own supervised task's worker**: Persona wakes supervisors automatically on worker stops/faults/questions; use `task_review(wait)` for external blockers or next check intervals.

## Common pitfalls

- **End your turn after registering unless already matched**: if the target state is already matched at registration, Persona resolves immediately without sending a duplicate wake; otherwise finish your turn instead of polling.
- **Keep webhook URLs private**: `kind: "webhook"` returns a single-use secret callback URL — never log it publicly or commit it.
- **Event subjects and targets**: for `kind: "event"`, pass `subject` (`"session_id"`, `"todo_id"`, or `"lease_id"`), exact `subject_id` (for sessions, a listed `machine/session_id` or a bare `session_id` on `machine` — missing or deleted sessions are rejected at registration), and `target` (`idle` matches `done`/`idle`; `finished` or `ended` also matches `offline`, `interrupted`, `archived`, and `deleted`) or `wake_on_change: true` (wakes on change from the first sample; session targets also wake on a match).
- **File watches stay in workspace**: `path` must live inside the session workspace; `action: "mtime"` wakes on change automatically.
