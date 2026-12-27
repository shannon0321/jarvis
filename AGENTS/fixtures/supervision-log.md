# Supervision log fixtures

Fixture directory `spec/fixtures/supervision-log/`.

What the supervision of a to-do came to: its ledger as the manager stores it → the verdicts `GET /api/v1/todos/{id}`
carries beside the row (`TodoSupervisionLog` in `schema/wire/todo-view.schema.json`) → the lines on the to-do's page. The manager's
log (`server/internal/assistant/supervision/log.go`) and the web app's words (`web/src/lib/supervision-log.ts`) answer every case.

| File | What it pins | Cases |
| --- | --- | --- |
| `cases.json` | A ledger → its verdicts, the one that stands, and their words | 17 |
| `main-replies.json` | A supervisor Agent asks twice on its goal and Main answers twice, from the tools to the task panel | 1 |

## Format

`{"version": 1, "cases": [...]}`; a case is `{name, description, source, input, expected}`.

- `input`: the ledger's `state`, `done_when`, `reviews`, `runs` and `escalation` as they are stored, and `agents`, the
  references (`machine/session`) of its supervisor Agents.
- `expected.supervision`: the `TodoSupervisionLog`, compared as JSON values.
- `expected.words`, by language: `standing`, the line over the to-do's Agents (none while no verdict stands), and `log`, the lines of its
  record, each "word｜what it says → whom it was handed to" (an Agent by its session's id here).

All data is made up. `UPDATE_GOLDEN=1` with the Go test rewrites `expected.supervision`. The words are written by hand.
`TestMainRepliesToSupervisorQuestionsStayOnTheGoal` generates `main-replies.json` from the detail response's
`supervision` field with fixed timestamps. The task panel replays it across list updates.

## The rules the cases pin

- A review is an entry, whoever gave it and in whatever turn (`sent_back_in_an_ordinary_turn`). A run that gave one only
  adds to it why the supervisor was called (`checked_then_accepted`); any other run is an entry by its recorded effect.
- A reply to a worker or supervisor Agent names the action and keeps its own answer and time. Old instructions without a recipient
  stay private (`runs_that_said_nothing`). A reply without an excerpt still names the action (`wait_that_is_over`).
- A wait on an Agent at work is no review: its sentence and its time stay with the run as its `look`, and the kind of a
  fault stands beside `worker_fault` (`looks_that_said_something`).
- The verdict that stands follows the to-do's state: `accepted_…`, `sent_back_…`, `waits_…`, `called_off`. An open
  question goes before it (`question_to_the_conversation_above`), and work handed in since has none (`handed_in_again`).
  While the to-do simply goes on it is the last thing the supervisor did or said; a wait or a question that is over says
  nothing any more, nor does what was before it (`wait_that_is_over`, `question_to_the_owner`).
- A run without an effect the ledger knows is a `heartbeat`. A supervisor's answer to a card is a steer and a decision.
- On the page, looks in a row are one line, and so are messages in a row that would read the same. A look has no word before what it
  says, and what is somebody's own words is told as it was written, in whatever language.
