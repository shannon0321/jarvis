# Scheduling with `schedule_followup` and `schedule_update`

The tools' descriptions hold what every call needs. This page holds the rest: timing rules, where a run goes, pushes and the Inbox, and the fields that change a scheduled task. A refusal says what to change; never send the same call again unchanged.

## What it schedules

- A one-off reminder or follow-up ("remind me at 15:00", "check again in an hour", "tell me when X finishes"): `at`.
- Work repeated on an interval ("every 30 minutes"): `every`.
- Work at a time of day, week or month ("every morning at 8", "weekdays at 18:00", "the 1st of each month"): `cron`, with `new_conversation: true` for a conversation per run.
- Get the owner's consent before creating recurring work. `list_followups` lists every task with its id; `schedule_update` changes one in place; `schedule_cancel` removes one.

## When it runs

- Times are in the owner's time zone. Check the next runs listed in the reply.
- `at` (follow-ups): an RFC 3339 time or a relative `30m`, `2h` or `1d`. With `every` it is the first run, by default one interval from now.
- `every` (follow-ups): from 5 minutes to 7 days. Set it once and never schedule the next run yourself: Persona runs a repeating task again on its own, and a run that schedules its next run under the same title or prompt is folded into the task.
- `cron`, instead of `at`/`every`: five fields, in the owner's time zone (`30 8 * * 1-5` is 08:30 on weekdays; the reply lists its next runs, so check them against the request),, minute hour day-of-month month day-of-week, such as `*/30 9-18 * * 1-5` or `0 10 1 * *`, or `@hourly`, `@daily`, `@weekly`, `@monthly` or `@yearly`. Runs are at least 5 minutes apart. Day 0 and day 7 are both Sunday, and when both day fields are restricted a day matching either runs. A seconds field, `@every` and `TZ=` are refused: for "every N minutes" use a follow-up's `every`.
- `until`: an optional end, an RFC 3339 time or `30m`, `2h` or `1d` from now, never a bare clock time. After it Persona turns the task off and records a skipped run instead of running it. Omit it to keep the current end; `null` clears it. A one-off ignores it.

## Where a run goes

- A follow-up's prompt comes back to this conversation at that time; with `new_conversation: true` it starts a conversation of its own.
- `fresh_each_run: true` starts a new conversation (or a fresh Agent for `new_agent`) for every recurring run; for Assistant chats the task's state note carries from run to run. A run saves it with `schedule_state_set` and the run key in its prompt, also from a later turn such as a background task's report; it counts once the run ends without an error.
- `agent_target` sends runs directly to a coding Agent on a computer without opening a relay Assistant conversation:
  - `mode: "reuse_agent"` with `machine` and `session_id`: sends each run directly to that existing Agent session. `if_busy` defaults to `"skip"` (skips if the Agent is busy so runs do not pile up) or `"queue"` (queues behind the active turn). If the Agent is stopped/offline while its computer is online, Persona resumes the original session automatically when allowed.
  - `mode: "new_agent"` with `machine` and `cwd` (and optional `launcher`, `model`, `effort`, `tier`, `if_busy`): starts a new dedicated Agent on the first trigger, saves its `session_id`, and automatically reuses that same Agent on every subsequent run unless `fresh_each_run: true`.
- Write the prompt self-contained: the run reads it without this conversation's context.
- A scheduled wake resets the conversation's message hop chain, at most once every 10 minutes.

## Pushes, the Inbox and reports

- Assistant conversations deliver each run through the normal turn-end notifications. For a schedule targeting a coding Agent, `push: "asked"` delivers a report or a final reply. `every` delivers a notification for each run. Omit `push` to keep an existing Agent schedule's setting.
- `inbox`, independent of `push`: `off` (the default for a new task); or `every`, where every run ends with a row Persona makes, for a briefing the owner follows daily. Set it only when the owner asked for Inbox rows. Omit it to keep the current value.

## Launcher, model and effort

- Runs use Main chat's launcher, model and effort. `launcher` gives a task its own, by a name on the computer where its runs start; empty clears it and follows Main chat again; omit it to keep the current one. A follow-up with its own launcher needs `new_conversation: true`: one that continues this conversation runs on this conversation's launcher.
- `model` is for that launcher (empty: the launcher's default); `effort` is thinking effort for Claude launchers (empty clears it). Without a `launcher`, either one pins the launcher the task runs on now. Omit them to keep the current values.
- The permission mode stays the owner's choice.

## Changing a task

- `schedule_update` changes a task in place by its `id` from `list_followups`. Pass only the fields that change; the others keep their values. It applies the checks of the app's editor, and a refused change leaves the task as it was.
- `at`, `every` and `cron` replace the timing together, with the meanings above: `cron` makes it a cron routine, `every` an interval (with `at`, its next run), `at` alone a one-off. Leave all three out to keep the timing.
- `enabled: false` pauses a task and `enabled: true` resumes it. `new_conversation: true` moves its runs out of the chat it came from; runs never move back into a chat.
- Making a one-off recurring, or changing when recurring work runs, needs the owner's consent, as creating it does.
- The reply lists each changed field before → after and the next runs: check them against the request.
- The owner can also change or pause a task in the app (Persona › Scheduled tasks).

## Recurring work on a supervised to-do

- For approved recurring work that advances a supervised to-do, pass its explicit `todo_id`; never guess it from a title. This conversation must supervise that to-do. Leaving `todo_id` out keeps the association, `""` clears it, and a one-off follow-up refuses it.
- From the second run Persona checks for progress: new Agent answers, tool calls (not waits or repeats), criterion changes or progress reports. After a long stall it asks the owner to Change approach or Keep waiting, even with `push: asked`.
