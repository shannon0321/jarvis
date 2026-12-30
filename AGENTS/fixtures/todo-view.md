# To-do view fixtures

Fixture directory `spec/fixtures/todo-view/`.

The view the manager works out for each to-do (`view` on a row of `GET /api/v1/todos`, #10226): its phase, section,
reason, line 2, times, marks, asks and steps, as computed by `server/internal/assistant/todo/projection`.
The shape is `TodoSummary` in `schema/wire/todo-view.schema.json`. The manager's projection
(`server/internal/assistant/todo/projection`) answers every case exactly, and its `next_change_at` is the moment the
view reads differently (`server/internal/assistant/todo/projection/fixtures_test.go`);
`scripts/test/test_wire_schema.py` holds every expected view to the schema, and the generated Go type reads each one back
unchanged (`server/internal/assistantwire/todo_view_gen_test.go`).

| File | What it pins | Cases |
| --- | --- | --- |
| `todo_view.json` | One to-do, its runs' sessions and pending cards → its view | 56: every phase and section at least once, every reason the hub produces, each kind of ask's risk, whose move each open one is |

## Format

`{"version": 1, "cases": [...]}`. A case is `{name, description, source, input, expected}`; the descriptions are
English.

- `input.now`: the moment the case is read at.
- `input.todo`: the to-do exactly as `GET /api/v1/todos` lists it today (the hub's `listedTodo`: every field Go always
  writes, `ask` while one waits). Its agents' titles equal their sessions' titles, so no case hangs on which one a run's
  title comes from.
- `input.sessions`: the linked sessions as the hub sends them to the apps (`state` already worked out), with the fields
  the case reads, as the triage fixtures carry them.
- `input.interactions` (optional, added here): the pending cards of its runs as the hub holds them
  (`proto.Interaction`: `id`, `machine_id`, `session_id`, `kind`, `questions`, `fields`, `secret`, `private`,
  `reversible`, …; the manager marks a health conversation's card `private`). A run that asks is asked by one of its
  own: the session's card before Persona's card about its turn (`tool_name` `persona_triage`), then the oldest, then
  the lesser `id`. A card of a session none of its runs is on is not its.
- `input.restored_at` (optional): the owner's latest restore of it, which counts as activity.
- `input.someday_until` (optional): until when the owner put it off (Someday).
- `input.loc` (optional): the owner's time zone (an IANA name), for a due day; UTC when absent.
- `input.steps` (optional, added here): its steps, the to-dos whose `part_of` names it, as the list carries them. A row
  does not list its own pieces, so `steps {done, total}` cannot be worked out from the to-do alone. Their runs'
  sessions are in `input.sessions` too.
- `input.closeout` (optional, added here): the request's parent closeout state, which the manager works out beyond the
  row; `holding` places it by row 12a.
- `input.worker_asked` (optional, added here): a worker's question to the to-do is open, which the manager reads off
  the ledger beyond the row.
- `input.superseded` (optional, added here): the to-do is a failed start whose work finished in a related to-do, one
  closed without a start error that has the same plan, PR, issue or title
  (related to-dos). The hub works it out over the whole list, as
  `spec/fixtures/todo-counts` shows.
- `expected.view`: the `TodoSummary`. Compare as JSON values: a field that is absent must stay absent. Optional
  booleans (`seen`, `can_wait`) are written only when true, an empty `args` is left out, and every time is RFC 3339 as
  Go writes it (`2026-11-10T09:00:00Z`, no `.000`).

All data is made up.

## The rules the cases pin

"Last activity" is the projection's (`lastActivity`
in `server/internal/assistant/todo/projection/runs.go`), with `restored_at` counting, and `someday_until` once it has passed. A
failed start is open: it has `start_error` and `start_failed_at`, and no `done_at` until somebody closes it.

| Case | View: phase · section · reason | Proposal 6.3 | Today's hub: section · rule |
| --- | --- | --- | --- |
| `failed_start_recent` | needs_you · needs_you · `failed_start` | row 1 | waiting · failed_start |
| `failed_start_days_later` | needs_you · needs_you · `failed_start` | row 1 | waiting · failed_start |
| `agent_asks_question` | needs_you · needs_you · `agent_asks` | row 2 | waiting · agent_asks |
| `interrupted_turn` | needs_you · needs_you · `interrupted` | row 2 | waiting · agent_asks |
| `interrupted_turn_its_supervisor_holds` | working · working · `interrupted` | row 5 | waiting · agent_asks |
| `owner_decides_decision` | needs_you · needs_you · `owner_decides` | row 3 | waiting · owner_decides |
| `supervisor_escalation_waits_on_main` | working · working · `persona_working` | row 5 | working · agent_running |
| `awaits_reply` | needs_you · can_wait · `awaits_reply` | row 4 | just_done · finished_unseen |
| `agent_running_with_steps` | working · working · `agent_running` | row 5 | working · agent_running |
| `parked_external` | waiting · waiting · `parked` | row 8 | other · rest |
| `finished_unseen` | ready · just_finished · `finished_unseen` | row 9 | just_done · finished_unseen |
| `finished_seen_recently` | ready · just_finished · `finished_recent` | row 9 | done · seen |
| `finished_seen_over_a_day` | todo · todo · `finished_seen` | row 11 | done · seen |
| `closed_unseen` | done · just_finished · `closed_unseen` | row 6 | just_done · closed |
| `held_delivery_closed_unseen` | done · just_finished · `closed_unseen` | row 6 | done · accepted |
| `holding_request` | waiting · waiting · `delivering` | row 12a | — |
| `canceled_seen` | done · done · `canceled` | row 7 | done · closed |
| `someday_until` | someday · someday · `deferred` | row 12 | other · rest |
| `rest_restored` | todo · todo · `rest` | rows 13, 14 | other · rest |
| `pr_open_waiting_for_merge` | waiting · waiting · `pr_open` | row 10 | pr · pr_open |
| `usage_limit_until_reset` | waiting · waiting · `usage_limit` | row 10 | other · rest |
| `starting_run` | working · working · `starting` | row 5 | working · agent_running |
| `background_work` | working · working · `background` | row 5 | working · agent_running |
| `persona_working` | working · working · `persona_working` | row 5 | working · agent_running |
| `superseded_failed_start` | done · done · `superseded` | row 7 | done · superseded |
| `reported_concern` | done · done · `reported` | row 7 | done · closed |
| `concern_never_inactive` | todo · todo · `rest` | rows 13, 14 | other · rest |
| `accepted_reopened_unseen` | todo · todo · `rest` | rows 13, 14 | done · accepted |
| `deployed_seen_recently` | ready · just_finished · `finished_recent` | row 9 | done · deployed |
| `review_pending` | ready · just_finished · `finished_unseen` | row 9 | just_done · finished_unseen |
| `cannot_be_done` | needs_you · needs_you · `owner_decides` | row 3 | waiting · owner_decides |
| `parked_on_someone_else` | waiting · waiting · `someone_else` | rows 8, 10 | other · rest |
| `parked_with_gate` | waiting · waiting · `parked`, with its `gate` | row 8 | other · rest |
| `step_decision_rolls_up` | needs_you · needs_you · `owner_decides`, from its step | row 3, 3.4 "Steps roll up" | shelved · stale |
| `someday_no_date` | someday · someday · `deferred` | row 12 | other · rest |
| `due_day_in_loc` | todo · todo · `rest` | rows 13, 14 | other · rest |
| `step_and_parent_both_ask` | needs_you · needs_you · `agent_asks`, from its step, with both asks | row 2, 3.4 "Steps roll up" | waiting · owner_decides |
| `steps_working_and_limited` | working · working · `agent_running`, from its step | row 5, 3.4 "Steps roll up" | shelved · stale |
| `finished_with_a_limited_run` | waiting · waiting · `usage_limit` | rows 2, 8b | other · rest |
| `someday_back` | todo · todo · `rest` | rows 12, 13, 14 | shelved · stale |
| `run_waits_on_agent` | waiting · waiting · `someone_else` | row 10 | working · agent_running |
| `run_waits_on_external` | waiting · waiting · `someone_else` | row 10 | working · agent_running |
| `transient_retry_waits_for_the_model` | waiting · waiting · `background` | rows 2, 8b | waiting · agent_asks |
| `working_and_waiting_runs` | working · working · `agent_running` | rows 5, 10 | working · agent_running |
| `usage_limit_before_run_waits` | waiting · waiting · `usage_limit` | rows 2, 10 | other · rest |
| `loop_waits_for_its_timer` | waiting · waiting · `timer` | row 8b | working · agent_running |
| `run_waits_unseen_without_wake` | waiting · waiting · `someone_else` | rows 8b, 9 | just_done · finished_unseen |
| `decision_safe_choice` | needs_you · needs_you · `owner_decides`, its ask `safe` as the manager lists it | row 3, 3.7 | waiting · owner_decides |
| `decision_irreversible_open` | needs_you · needs_you · `owner_decides`, its ask `open` as the manager lists it | row 3, 3.7, 5 decision 4(a) | waiting · owner_decides |
| `decision_visible_to_others_open` | needs_you · needs_you · `owner_decides`, its ask `open` as the manager lists it | row 3, 3.7, 5 decision 4(a) | waiting · owner_decides |
| `retry_is_safe` | needs_you · needs_you · `failed_start`, from its step, its retry `safe` | row 1, 3.4 "Steps roll up", 3.7 | other · rest |
| `failed_start_without_origin_has_no_retry` | needs_you · needs_you · `failed_start`, no ask | row 1 | waiting · failed_start |
| `run_question_with_options_safe` | needs_you · needs_you · `agent_asks`, a `question` by its card, `safe` | row 2, 3.7 | waiting · agent_asks |
| `run_plan_open_with_card` | needs_you · needs_you · `agent_asks`, a `plan` by its card, `open` | row 2, 3.7 | waiting · agent_asks |
| `run_permission_is_tool` | needs_you · needs_you · `agent_asks`, a `tool` by its card, `open` | row 2, 3.7 | waiting · agent_asks |
| `own_timer_unseen` | waiting · waiting · `timer` | row 8b | — |
| `tests_run_on_beside_a_timer` | working · working · `background` | row 5 | — |
| `command_only_waits` | waiting · waiting · `command` | row 8b | — |
| `handed_in_with_a_timer_left` | ready · just_finished · `finished_unseen` | row 5a | — |
| `parked_beside_an_own_timer` | waiting · waiting · `parked` | row 8 | — |
| `supervisor_looks_again` | waiting · waiting · `check_ahead` | row 12b | — |
| `a_stop_is_not_believed_at_once` | working · working · `agent_running` | row 8c | — |
| `a_look_is_no_work` | waiting · waiting · `check_ahead` | row 12b | — |

The last column is what the hub's former triage (`triageTodo`, since removed) answered for the same input, for the
web's shadow comparison; the view differs from it only where 6.3 changes a rule. It was computed as of commit
`d477f040e2` with the case's `loc`, `restored_at` and `superseded`; nothing pins it, and it is a record of that rule. The cases with steps give today's hub the to-do alone: it reads
no steps.

### Fields

- `next_actor`, whose move an open to-do is (`server/internal/assistant/todo/projection/actor.go`; absent on a closed
  one): `owner` exactly for the rows in Needs you or Can wait, a pending queue decision and the owner's own to-do (no
  origin, no supervision, no Agent); for an interrupted run the owner when nobody supervises the to-do, only the owner
  can recover the error or its supervisor Agent is gone, else Main (a conversation supervises it, or its supervisor
  Agent escalated) or `supervisor`, the row then in Working with the `interrupted` reason, and none once its supervisor
  parked it after the cut (the park places it). A pending review belongs to its keeper and verified work belongs to Main.
  Reject assigning the review back to the worker just because its turn is still running (`TestEveryOpenTodoHasOneNextActor`).
  The system (`system`) takes other `agent_running` rows and also `starting`, `queued`, `background`,
  `usage_limit`, `timer` and `command`, except that while a worker's question to the to-do is open (`worker_asked` in a case's
  input) its keeper has these, the worker running on or not; `external` for `parked`, `someone_else`, `pr_open`, `deferred` and an open `delivering` (a request
  holding on a step's delivery); `main` for `persona_working`, or `supervisor` while its supervisor Agent holds the
  question of a run and has not passed it up;
  otherwise its keeper: its supervisor Agent (the owner once it is gone), Main for a to-do a conversation supervises or
  dispatched and for a concern, the owner for one nobody dispatched. A run that works or waits keeps an interruption
  beside it from holding the to-do. The cases name no supervisor Agent that is gone and no turn error only the owner can
  recover: those facts come from beyond the row (`actor_test.go` and `spec/fixtures/entries` pin them).

  So does this one: a failed start or an interrupted run that is the owner's is `main`'s, in Working (`persona_working`,
  or `interrupted`), once the owner sent Main a message that names the to-do in a context block, until the turn of Main
  that has the message ends. A failure after the message is the owner's. A message that starts no turn counts for 5
  minutes, one that came as a turn ended for 10 seconds after it; one that was refused, or whose Main is out of reach,
  does not. The manager works this out from the turn it holds in memory: after a restart the move is the owner's
  (`actor_test.go`, `spec/fixtures/cockpit/handed_over.json`).

- `wait`, what brings an open to-do on while nobody is at it (`TodoWait`: `kind`, `who`, `what`, `until`, `since`,
  `more`), on every Waiting row that names it and on no other row; see "What a row waits for".
- `since`, when the reason began: `start_failed_at` for `failed_start`, `done_at` for closed to-dos; the deciding run's `state_since`
  (else its `updated_at`) for `agent_asks`, `interrupted`, `awaits_reply`, `persona_working`, `agent_running`,
  `starting`, `background`, `usage_limit` and a run's `someone_else`; the moment the work finished for the three
  `finished_*` reasons (the unread run's `state_since`, the accepting review's `at`, the delivery's `at`, the
  supervision's `pending_since` for a review not done yet, else the ask's `asked_at`); the ask's `asked_at` for
  `owner_decides` (the supervisor's open escalation's or the delivery gate's timestamp when there
  is no ask). A parking review's
`at` supplies `parked` and a park's `someone_else`. Absent for `pr_open`, `deferred` and `rest`.
- `next_change_at`, the next moment time alone changes the view (any field but `rank`): the first end of a window the
  rules read, of the to-do and of its open steps, at which the view reads differently. The windows: `done_at` + 24
  hours for closed work (then Done); `seen_at` + 24 hours for
  finished work (then `finished_seen`); the reset + 10 minutes of any run's usage limit (then the run reads as cut off,
  `interrupted`, in Needs you), whichever row holds the to-do now; 25 seconds after a run's turn ended without saying what
  comes next (then it is no longer counted as work); 5 minutes past the time of a timer the run set itself and of its
  supervisor's next look (then a wait that woke nobody counts no more); the `wake_at` + 5 minutes of a retry the hub has
  scheduled (then the hub drops the wake as long overdue and the run reads as cut off); each PR's `checked_at` + 15
  minutes (then the facts are stale); the end of a message to Main that started no turn (then the owner's again);
  `someday_until` (then back in its place); the last activity + 48 hours, or the
  end of its due day in `loc` (its `due_at`) when that is later, for a task that can still get the Inactive mark.
  Absent when none of them changes the view: a park's end, the hub's next wake of a run that waits, a decision's
  default and Someday with no date change nothing by themselves. Windows are half open: at `next_change_at` the new
  view holds.
- `rank`: 0 in every case here, since each case lists one row. `spec/fixtures/todo-counts` pins the order within each
  section across a list (`ranked_list`, `ranked_steps`, `waiting_ranked_by_wake`).
- `seen`: `seen_at` is at or after the moment that put the to-do where it is (`done_at` for a closed one, the last
  activity otherwise; the SOP's "Seen"). On a row a step leads or adds asks to, the latest activity of the to-do and
  of those steps.
- `inactive`: the last activity, set when no row above 13 placed the to-do, nothing moved for 48 hours, and it is
  shelvable as the SOP's "Shelving" says (an Agent was linked or a conversation handed it out, no due date ahead, not
  an open concern). Never while a computer one of its runs is on did not answer the hub (see
  "Judgement calls"; the cases give every session, so none shows it).
- `can_wait`: true in the Can wait section.
- `asks`: only on rows in Needs you or Can wait that an ask holds there, the most urgent first: a failed start's retry;
  then every run that waits on the owner, the oldest first; then the to-do's own decision, when one also waits.
  - `id`: whose ask it is, `@`, and when it was asked, so a later ask of the same kind never takes an earlier one's id:
    `todo:<kind>@<round>` for the to-do's own ask with a round (`todo:decision@2026-11-10T09:00:00Z`);
    `todo:retry@<start_failed_at>` for a failed start, since a retry that fails again stores a new one;
    `run:<machine_id>/<session_id>@<state_since>` for a run's ask (its `updated_at` when it has no `state_since`, as for
    `since`), since a session gets a new `state_since` each time it comes to wait on the owner. Each time is written as
    the input lists it.
  - A to-do's decision: `round` is the ask's `asked_at` exactly as listed, `text` its `question`, `recommend` and
    `options` as listed, `default_at` its `deadline` when its `default` is `taken`,
    `risk` the listed ask's `risk` (`open` when it lists none, or a value this projection does not know). The cases
    copy what the manager lists: `TestTodoFixturesListTheManagersRisk` (`server/internal/assistant/todo_ask_test.go`)
    checks every listed `risk` in these cases and in `spec/fixtures/todo-counts` against the manager's rule wherever
    what the ask lists tells it.
  - A failed start of a to-do with an `origin`: one `retry` ask on the to-do, with no round and no text (line 2 carries
    the error), `safe`. A failed start with no `origin` has no ask: the hub starts again only a to-do a conversation
    opened (`POST /api/v1/todos/{id}/retry` refuses the others), so its row only says why it did not start.
  - A run that waits on the owner: one ask with `run`, and `text` from the session's `asks` (else its
    `attention_reason`). Its `kind` and `interaction` come from the run's pending card, as `input.interactions` says
    (see "Risk and the lock screen"); with no card, a `question` with no `interaction`.
  - `risk` and `lockscreen` on every ask: `lockscreen` is `open_only` exactly when `risk` is `open`, else `answer`.
  - A conclusion that says the work cannot be done: a `decision` with its round and no text or options.
  - A step's ask on its parent's row: `step:<step id>/` and the step's own id.
  - A to-do with steps: its row, when in Needs you or Can wait, lists its own asks and those of every open step in
    Needs you or Can wait, since a step is never a row of its own: first the asks of the part whose line the row
    shows (the to-do's own or the leading step's), then the others, Needs you's before Can wait's, the oldest `since`
    first, the to-do's own before its steps' on a tie; each part's asks keep their own order.
- `steps`: `done` counts the closed steps (a failed start is open), `total` all of them; absent when there are none.
  `closeout` is `holding` when every step is closed and one went out short of live: the parent is then Waiting with
  the `delivering` reason (row 12a, `holding_request`; the closeout state comes from beyond the row).
- `gate`, on a Waiting row, what it waits on outside: a park's own words as task_review's wait gave them (`label`,
  `summary`, else the park's reason, `actor`, `link`), its `until`, `count` from the second park in a row and `watched`
  when a watch probes it; an open pull request's `link`; a delivery's own line as `summary` and the pull request as
  `link`. Every part is free text: clients draw it as it is and choose no words or icons by it.
  Live work leads first: while the to-do or one of its open steps is in Working and its own facts wait on nobody (its
  own section is neither Needs you nor Can wait), it is in Working, led by itself or its oldest working step, whatever
  another step asks; it lists no asks, and a step of it in Needs you is a row of its own in the counts. Otherwise an
  open to-do is led by its most urgent open step when that is ahead of its own section (proposal 3.4 "Steps roll up",
  6.2 invariant 6): the first step in Needs you, else Working, else Waiting, else Can wait, the oldest step on a tie; a
  step's Can wait leads only a to-do in To do, Just finished or Someday. The to-do then takes the step's phase,
  section, reason, `since`, `can_wait` and line, has no Inactive mark, and lists asks as `asks` says. A working step
  that leads takes `next_actor` off the owner unless a queue decision about the to-do waits.

### Risk and the lock screen

How risky answering an ask is (proposal 3.7 "Answers and taps per surface", 5 decision 4 (a)): `safe`, the row, its
card and a push may answer it in place; `open`, the owner answers it after a look, at its home, and a push about it
offers nothing on the lock screen (`lockscreen` `open_only`).

| Ask | `kind` | `risk` |
| --- | --- | --- |
| The to-do's decision, or a conclusion that says it cannot be done | `decision` | the listed ask's `risk`: the manager's rule (`askRisk` in `server/internal/assistant/todo_ask.go`) makes it `open` when `why_owner` is `irreversible` or `visible_to_others`, or Persona would take it at a deadline that cannot be undone, also once that deadline was handled and the list no longer shows it; else `safe` |
| A failed start's retry | `retry` | `safe` |
| A run's card a notification may answer: one question with options (single or multiple choice), no fields, not `private` | `question` | `safe` |
| The same card when its asker says going ahead cannot be undone (`reversible` false) | `question` | `open` |
| A run's card: several questions, a question to answer in words, a Just me turn's or a health conversation's question (`private`), or a dialog on the screen | `question` | `open` |
| A run's card: a tool approval | `tool` | `open` |
| A run's card: a plan | `plan` | `open` |
| A run's card: fields to fill in, or an MCP server's form | `form` | `open` |
| A run's card that asks for a password (on the screen, or a field to fill in) | `secret` | `open` |
| A run that asks with no card the hub holds | `question` | `open` |

### Line keys

`line {key, args}`: clients say each key in their own words from stage 2 on; no hub catalog carries text. Args are
strings, and a time is absolute RFC 3339. The keys are stable identifiers: never renamed or reused.

| Key | Reason | Args |
| --- | --- | --- |
| `failed_start` | `failed_start` | `error`: the to-do's `start_error`, the hub's text (see "Judgement calls") |
| `agent_asks` | `agent_asks` | `run`: the asking run's title; `text`: what it asks (as its ask's `text`), absent when nothing says |
| `interrupted` | `interrupted` | `run` |
| `decision` | `owner_decides` | `text` is the question, the typed owner's wait reason, the supervisor's open escalation (its report's text), or the delivery gate. `recommend` carries an optional recommendation. |
| `decision_default` | Historical `owner_decides` line from an older manager | `text`; `recommend`; `default_at` |
| `cannot` | `owner_decides`, for a conclusion that says it cannot be done | none |
| `awaits_reply` | `awaits_reply` | `run`; `text`: the session's `asks`, absent when it has none |
| `working` | `agent_running` | `run`; `text`: the run's `activity`, else the first line of its `last_text`; absent when neither |
| `persona_working` | `persona_working` | `text`, as for `working` |
| `starting` | `starting` | `run` |
| `background` | `background` | `run` |
| `parked` | `parked`, `someone_else` | `reason`: the park's reason; `until`: the park's end |
| `finished` | `finished_unseen`, `finished_recent` | `run`: the run whose turn finished; absent when a review not done yet or the ask says it finished |
| `accepted` | none any more: older managers sent it for accepted work the hub had reopened | none |
| `deployed` | `finished_unseen`, `finished_recent`, for deployed work | none |
| `pr_open` | `pr_open` | none: line 2 never names a PR (the row's `gate` links it) |
| `usage_limit` | `usage_limit` | `run`; `resets_at`: when the limit resets, absent when not known |
| `run_waits` | `someone_else`, for a run whose turn ended blocked on another Agent or a named outside event | `run`: the waiting run's title; `on`: `agent` (another Agent) or `external` (an outside event) |
| `finished_seen` | `finished_seen` | `at`: when it finished (its `since`) |
| `completed` | `closed_unseen` or `completed`, a to-do closed any other way | `by`: its `done_by` (`auto`, `review` for an accepting review), absent when the owner closed it |
| `canceled` | `closed_unseen` or `canceled`, a cancelled to-do: `done_by` `review` with the ledger's `state` `cancelled` (or a `cancelled_at`) | `reason`: the first line of the cancelling review's `note`, else its `cancelled_reason`; absent when neither |
| `reported` | `closed_unseen` or `reported`, a concern closed by its report | none |
| `superseded` | `closed_unseen` or `superseded`, a failed start whose work finished in a related to-do | none |
| `someday` | `deferred` | `until`: `someday_until`, absent for Someday with no date |
| `delivering` | `delivering` | `step`: the step's title on a request holding on it |

A `rest` row has no line: line 2 of a plain To do is the first line of its notes, which every client already has. A
parent that carries a step's state (see `steps`) takes the step's line with one more argument, `step`: the step's
title.

## Judgement calls

Where the proposal and today's code leave a choice open, these cases make it; change a case and this list together.

- **Can wait** contains runs that await a reply in plain text. A stored `needs_user` review is historical.
  Active decisions include external requests, expired native questions, a supervisor Agent's open
  escalation (`supervision.escalation`: a question or blocker it reported to Main or the owner) and delivery gates.
- **A run's ask is what its card asks.** The session list says that a run waits, not which card it shows; the manager
  hands over the pending cards it holds, and the run's own (the session's card before Persona's card about its turn,
  as the session list reads them, then the oldest, then the lesser id, so two reads name the same one) says the kind
  and carries its id (`interaction`), which clients answer through `POST /api/v1/interactions/{id}/resolve`. A run whose card the hub does not hold (it raised it
  on another manager, or the card ended while the session still says it waits) asks a `question`, `open`.
- **A run's ask is safe exactly when a notification may answer its card.** Choosing one of the answers offered is what
  a row or a push can do without the run's page, and the hub's push offers them for one question with options, no
  fields, nothing private and no asker who said going ahead cannot be undone, the card's twin of a decision that
  cannot be undone (`proto.Interaction.OneTapQuestion`, which the push and the view share); a plan, a tool approval, a
  form or a secret needs a look at what the run wants, and so do several questions, a question to answer in words and
  a dialog on the screen. What a tool would do is not read yet.
- **The decision's risk is the manager's, read off the list.** The list hides a deadline once it was handled and does
  not carry whether taking a decision at its deadline can be undone, so the rule cannot be worked out from the row; the
  manager writes it on the listed ask (`risk`), one rule for the list, the view and every place that answers it.
- **No ask for an interrupted turn or a reply awaited in text**: neither has a card to answer; the owner continues or
  replies in the run's session.
- **A park's end sets no `next_change_at`**: it passing changes nothing by itself (SOP rule 5a); the hub's wake at that
  time is a new fact, and so is a decision's default being taken at its deadline. The hub's next wake of a run that
  waits (`work.wake_at`) sets none either: the run working again is a new fact, and the hub dropping a wake long
  overdue changes only the rank. A retry's wake is the exception (see the retry below).
- **A failed start needs the owner however old it is**: nothing works on it and nothing will, so only a retry, a new
  plan for it or a close moves it on. An edit changes nothing about that, and it never gets the Inactive mark.
- **`failed_start`'s `error` is the hub's text**, written once in the language of the moment the start failed: the
  to-do stores no error code (the plan keeps one). It is the only argument a client shows as it is. When the to-do keeps
  the code, a `code` argument (a key of its own) comes beside it, and clients say that instead.
- **A run's ask id follows the session's `state_since`**, the only moment per ask the session list carries. A session
  that asks twice without leaving Needs you keeps one id, as it keeps one ask in this list; a hub restart resets
  `state_since`, which gives an open ask a new id, so a client shows it again rather than hide a new one. The card's
  own id rides beside it (`interaction`): it names the card to answer, not the ask, since a session may end one card
  and show another while it keeps waiting.
- **A line's run text** prefers the run's `activity` (what it does now) to its `last_text`.
- **Several runs:** the first that holds of asks, a usage limit, cut off, awaiting a reply, background work that goes
  on, a wait, unread, starting and running decides each run's state. The rows pick a run by its state, in the table's
  order (Working takes a run that works, else one that starts, else one in the background; Waiting takes a run on a usage
  limit, else one that says what brings it back), and among runs in the same state the first in the list's order (the
  newest link first), except that every asking run is an ask, the oldest first. So a run that works keeps its to-do in
  Working while another of its runs waits (`working_and_waiting_runs`). A run the hub does not list reads as offline and
  places nothing.
- **A computer that does not answer** the hub's session list leaves its runs offline, and the to-do gets no Inactive
  mark (nor a `next_change_at` toward one): a run there may be working on it, as the direction tree judges no task
  stuck then.
- **`persona_working` is one of Persona's own conversations** (a session with `assistant: true`) linked as the
  to-do's run and working; the line says it as Persona's, without the conversation's title. It is also a supervised
  run's question that the owner was not asked: its supervisor or Main holds it, parked or not. The to-do comes to Needs
  you when the card is handed to the owner, never before.
- **A run that waits on another Agent or an outside event is Waiting** (decided in #10226): its turn ended blocked
  on another Agent (`work.on` `agent`) or on an outside event it names (`external` with a `work.wait`), such as a
  deploy, CI or a time, and the hub wakes it to check, when its wake switch is on. 3.4 files "what wakes it" waits
  under Waiting, so the owner sees what the to-do waits for instead of a spinner: reason `someone_else`, line
  `run_waits` (`run_waits_on_agent`, `run_waits_on_external`), row 8b. A usage limit comes first
  (`usage_limit_before_run_waits`); its own wait (`external` with a `resets_at`) is never a named one: the rows read the
  limit itself. An open pull request (row 10) comes after it.
- **`background` is work of a run's own that goes on after its turn** (a subagent, a workflow, a command that does
  something: `background_working` and not `background_waiting`, the manager's word on the row); the to-do stays in Working.
  A run that only waits is Waiting under what it waits for, never in Working (see "What a row waits for").
- **A named wait nobody has seen is Waiting all the same** (`run_waits_unseen_without_wake`): what brings it on is known,
  so it does not read as finished, whether or not the owner has seen the turn.
- **A moment's model failure the hub retries is not cut off** (`transient_retry_waits_for_the_model`): the session keeps
  its `turn_error`, but while the hub's "Continue" is on its way (`work.on` `transient` with a `wake_at`) the run waits
  for the model, as the hub writes no Interrupted receipt until its retries run out (automatic continuation after
  transient errors). The hub drops a wake 5 minutes after it was due (`wakeGrace`), and so does the view, which names that
  moment as `next_change_at`: with no `wake_at` the run reads as cut off while its `turn_error` stays, and with neither
  nothing brings it back, so it places nothing. Today's hub reads it as cut off at once.
- **"Cannot be done" is the owner's decision** (row 3): an ask on the to-do, kind `decision`, with nothing to choose
  from on the row.
- **Finished work stays in Just finished while nobody has seen it**, however long: deployed, a run's unread turn,
  a review not done yet, or the ask saying done or please verify (row 9). Deployed work never reads as `pr_open`; an
  open concern is never deployed. Accepted work is closed; reopened, it is open work again and its acceptance history.
- **A plain "Please verify" is a finish, not `verify`**: it stays in Just finished as the SOP's "Decision table" keeps
  it (see "Not produced yet").
- **A park on someone else is `someone_else`**, with the park's line: row 8 places it, and its `waiting_on` names the
  reason row 10 has for it.
- **Closed work is done, wherever its delivery stopped** (rows 6 and 7): a delivery `pr`, `merged` or `off` changes
  neither phase nor section. Clients still say how far it shipped, from the to-do's `delivery`. Only a request whose
  closeout holds on such a step waits (row 12a).
- **Steps roll up only into Needs you, Working, Waiting and Can wait**, and only when ahead of the parent's own
  section; the oldest step in the most urgent of those leads. Live work comes first: a parent at work, or with a step
  at work, stays in Working while another step asks the owner, and that step is a row of its own in Needs you
  (`steps_working_and_limited`); only the parent's own wait on the owner keeps it in Needs you. A step's Can wait comes
  after live work: it is listed, not counted, so it never pulls a parent that works or waits into the fold, and its ask
  is then on its own page only. A closed parent stays done (6.2 invariant 1), and its open steps are rows of their own
  then. A step whose finished work nobody has seen does not make its parent look finished.
- **A to-do and its steps that all ask show every ask on one row** (`step_and_parent_both_ask`): the row's line and
  first ask are the leading part's, and the count is one (3.4 "Two asks show '2 asks' and the more urgent one", 3.7).
- **Someday with no date** is `someday_until` at `9999-12-31T00:00:00Z` or later, as the hub stores it: no `until` and
  no `next_change_at`. Someday is row 12, so a failed start that was put off still needs the owner, and
  finished work still shows as finished.
- **Coming back from Someday counts as activity** (`someday_back`): a task put off for weeks returns without the
  Inactive mark, which it gets 48 hours after its return if nothing moves.
- **A cancellation is read off the ledger**, as the web reads it: the list sends a cancelled to-do's `done_by` as
  `review`, and its supervision's `state` says `cancelled` (`canceled_seen`). An owner's close of a task once cancelled
  and reopened is the owner's (`done_by` empty).
- **A start that fails on a to-do already closed** changes nothing: it stays closed, with the close's `done_at`.
- **A due day ends at midnight in `loc`**, and a task due ahead gets no Inactive mark (`due_day_in_loc`, where the day
  has ended in UTC but not in the owner's zone).

## What a row waits for

A turn that is over is not work, and an Agent that waits is not finished. The manager says, once per row
(`assistant/sessionwait`), what brings an Agent back by itself (`session.wait`); the view takes it, or says what else
brings the to-do on. The kinds, the first that holds winning: `outside` (somebody or something: an approval, a deploy, a
watch), `task` (a task before it, or a free slot), `model` (a usage limit, a retry), `agent` (another Agent's answer),
`command` (a background command that only waits), `timer` (a time the Agent set itself), `check` (its supervisor's next
look; `who` is `main` or `supervisor`). Two rules hold over every case: a row never has an open turn and a `wait`, and
work that moves is never a wait.

The order a row is placed by (rows not listed are as above): closed, failed to start, asked, the owner decides, can wait,
working (background work that goes on included), handed in (row 5a: whatever else still stands, its review comes first),
parked (row 8), watched or in a lease (8a), queued, its Agent's own wait (8b), stopped less than 25 seconds ago (8c: it
still counts as work, and `next_change_at` names when it stops counting), finished recently (9), an open pull request
(10), finished and seen, the reminder, someday, holding, and last the supervisor's next look (12b, `check_ahead`: nothing
else says what comes next).

- **A supervisor Agent's look is no work**: while another Agent or an open step does the to-do's work, its supervisor's
  turn places nothing (`a_look_is_no_work`); a supervisor alone on a request does the work itself.
- **Nor is a parked Agent's own**: a turn the parked to-do's Agent began by itself (`woke_by_task`) places nothing
  until it is work on the to-do. It becomes work, and ends the park, once it lasts two minutes, reports, or gets a
  message, the owner's or a manager's (`assistant/supervision.ShortWake`); one that ends sooner, with something left
  that brings the Agent back, tells the supervisor nothing, and one that leaves nothing is a stop like any other.
- **A park's time is the time said**, also where the parked Agent looks by a timer of its own
  (`parked_beside_an_own_timer`). A park for a date alone says whose look it is, as `check`.
- **A wait long past its time counts no more**: 5 minutes after a timer's or a look's time, 10 after a usage limit's
  reset.

**Task dependencies.** A queued task is in Waiting, with System holding the next move. Its `waiting_on` links name
the tasks it waits for. A dependency that ended without completion has `ended: true` and Main holds the next move.
`unblocks` gives the reverse links. `steps` counts closed, working and queued subtasks.

## Not produced yet

The projection never answers these reasons, since today's list row carries no input for them; each comes with the
fact it needs, adding a case here:

- `verify` (6.3 row 3, a Check the result that blocks under Needs you): which asks block is open while #10047's work
  on personal verification is in flight; a plain "Please verify" stays a finish (row 9).
- `stopped_unfinished`: a run's end reason, which the session list does not carry yet.
- `steps_proposed`, `signin` and `duplicate`: no such ask exists on the hub yet.
- `computer_offline`: Start When It's Back has no state yet. An open to-do whose runs' computer is away (`orphaned`
  with reason `offline`) waits for nothing that wakes it, so it stays where the other rows put it.
- `scheduled_report`: the to-do keeps no report schedule.

## Run

```sh
(cd server && go test ./internal/assistant/todo/projection)                   # the projection answers every case
python3 scripts/test/test_wire_schema.py                                      # every view holds to TodoSummary
(cd server && go test ./internal/assistantwire -run TodoView)                 # Go reads and writes each one back
```
