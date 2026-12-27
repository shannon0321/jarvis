---
summary: Timing rules (at/every/cron/until), routing targets (conversation vs agent_target), and launcher/model selection.
---

# `schedule_followup`: timing and targets

## Timing (owner's timezone)

- `at`: RFC 3339 timestamp or relative duration (`30m`, `2h`, `1d`). With `every`, sets the first run (defaults to one interval from now).
- `every`: interval from `5m` to `7d`. Set once — never schedule the next run manually from inside a run.
- `cron`: 5-field expression (`minute hour day-of-month month day-of-week`, e.g. `30 8 * * 1-5` or `*/30 9-18 * * 1-5`) or `@hourly`/`@daily`/`@weekly`/`@monthly`/`@yearly`. Runs must be >=5 minutes apart. Day `0` and `7` are both Sunday. Seconds fields, `@every`, and `TZ=` are refused.
- `until`: optional end timestamp (RFC 3339 or `30m`/`2h`/`1d`, never a bare clock time). After `until`, Persona disables the task and logs a skipped run. Ignored on one-offs.

## Where runs go

- Default: wakes this conversation.
- `new_conversation: true`: opens a dedicated conversation for the schedule.
- `fresh_each_run: true`: starts a fresh conversation (or fresh Agent for `new_agent`) on every run; assistant chats carry state across runs via `schedule_state_set`.
- `agent_target`: sends triggers directly to a coding Agent without an assistant relay chat:
  - `{"mode": "reuse_agent", "machine": "<id>", "session_id": "<id>", "if_busy": "skip" | "queue"}` (`if_busy` defaults to `"skip"`; resumes stopped Agent when allowed).
  - `{"mode": "new_agent", "machine": "<id>", "cwd": "<path>", "launcher"?, "model"?, "effort"?, "tier"?, "if_busy"?}` (starts a dedicated Agent on run 1 and reuses it thereafter unless `fresh_each_run: true`).

## Launcher, model, and effort

- Runs inherit Main's launcher/model/effort unless overridden (`launcher` needs `new_conversation: true`). Empty string clears an override; permission mode always stays the owner's setting.
