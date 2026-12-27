---
summary: Schedule a one-off follow-up, interval task, or cron routine targeting this chat, a new chat, or a coding Agent.
shared_topics:
  - asking-the-owner
---

# `schedule_followup`

Use `schedule_followup` to schedule a future one-off wake (`at`), fixed-interval job (`every`), or calendar routine (`cron`) in the owner's timezone.

## When to use

- One-off reminders or delayed checks ("remind me at 15:00", "check again in 1 hour"): set `at`.
- Repeating interval patrols ("every 30 minutes"): set `every` (5m–7d) with owner consent.
- Calendar-aligned routines ("weekdays at 08:30", "1st of each month"): set 5-field `cron` with owner consent.
- Direct Agent schedules without an assistant relay chat: pass `agent_target` (`reuse_agent` or `new_agent`).

## When NOT to use

- **Not without owner consent for recurring schedules** (`every` or `cron`), and **never schedule irreversible actions unattended**.
- **Not to edit an existing schedule**: modify in place with `schedule_update(id, ...)`.
- **Not to wait for an async event/process/HTTP condition**: use `watch_register` instead of polling on a schedule.
- **Not to self-reschedule repeating tasks**: Persona re-triggers repeating tasks automatically.

## Common pitfalls

- **Write `prompt` completely self-contained**: scheduled runs read it without this conversation's context.
- **Verify the returned next runs** against the owner's timezone and request.
- **Cron rules**: 5 fields only (or `@hourly`/`@daily`/`@weekly`/`@monthly`/`@yearly`, at least 5 minutes apart); seconds fields, `@every`, and `TZ=` are refused.
- **Custom `launcher` on a follow-up requires `new_conversation: true`**.
- **Supervised `todo_id`**: pass only an explicit `todo_` ID supervised by this conversation on an approved recurring task (never on a one-off, never guessed from a title).
