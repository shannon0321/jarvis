# Assistant entry fixtures (Needs you, and the Agents of no task)

Fixture directory `spec/fixtures/entries/`.

These cases pin what waits for the owner, under which task an Agent's question stands, and which Agents at work belong
to no task (`assistantEntries`, `web/src/lib/assistant-entries.ts`). Where every other task stands is the mission's
(`web/src/lib/mission.ts`), so the web reads `needs_you` and the Agent rows of `running` here, in the cases of the main
conversation; the Go projection reads `next_actor` and the views. The other lists of `expected` are the split the
retired tray showed.

| Rule | Source | Cases |
| --- | --- | --- |
| Each thing is one row in exactly one entry; Needs you wins. A displayed open task carries its current agents, including a task made by hand: they are not also Agent rows. | `assistantEntries` (web) | `running_task_once_without_its_agent`, `task_agent_question_only_in_needs_you`, `manual_task_question_has_one_task_row`, `manual_running_task_folds_current_agent` |
| Once the task is done or its link is released, a still-active Agent belongs to no open task. Historical links do not hide it. The mission files one whose last task is a subtask of an open goal under that goal (`web/src/lib/mission.test.ts`), any other as a row. | `assistantEntries` | `done_manual_task_releases_running_agent`, `released_manual_link_does_not_hide_agent` |
| A task is in Needs you while one of its current agents asks something (a pending card), and once the action that answers its own decision is published (`view.attention`). A decision nobody can answer yet, an interruption and a failed start stay with the task in In progress, their row saying so. | `assistantEntries`, `taskOwnerAction` | `task_waiting_for_decision_only_in_needs_you`, `interrupted_and_failed_tasks_need_you`, `owner_decisions_stay_in_needs_you_during_a_fresh_review`, `finished_tasks_with_leftover_asks_in_neither` |
| A supervisor's review is never the owner's to answer, however long it has waited; an asking Agent is, however young the review. | `assistantEntries` | `supervisor_review_in_progress`, `supervisor_review_with_open_pr`, `overdue_supervisor_review_needs_you`, `review_without_pending_since_needs_you`, `task_waiting_for_review_only_in_needs_you`, `owner_decisions_stay_in_needs_you_during_a_fresh_review` |
| Once answered it goes back to In progress. | | `answered_task_back_in_progress` |
| `view.next_actor` says whose move an open to-do is: a task is the owner's (Needs you) exactly when it says `owner`, and is never `interrupted` otherwise: an interruption its live supervisor holds, or one its supervisor parked afterwards, is not the owner's; one whose supervisor Agent is gone falls back to the owner. A to-do closed as superseded (`done_by` `superseded`) is in no entry, Finished included. | `assistantEntries`, `todoStatus` (web); `server/internal/assistant/todo/projection` `next_actor` | `interrupted_taken_over_by_main_and_parked`, `interrupted_replaced_by_a_new_todo`, `interrupted_supervisor_gone`, `interrupted_supervisor_alive` |
| A failed start whose work finished in the same brief lineage is closed, as the To-dos page has it: in neither entry; another failed start still needs the user. | the view's `superseded` line | `superseded_failed_start_in_neither` |
| An Agent that belongs to no task (`dockAgents`) is a row: Needs you while it asks, at work while it works; idle, unread and the assistant's own sessions are in neither. | `dockAgents` | `manual_agent_question_only_in_needs_you`, `manual_agent_working_only_in_progress`, `manual_agents_only_in_the_main_conversation` |
| An Agent several tasks list has one home: the task the hub ties its session to (`Session.todo`) when it lists it, else the first that lists it (the oldest task; the web does not read a plan's order). Only that task's row has the Agent's cards and counts them; the others do not wait on the user for them. | `assistantEntries` (web) | `shared_agent_asks_under_its_tied_task`, `shared_agent_untied_asks_under_its_first_task`, `shared_agent_untied_asks_under_its_first_plan_task` |

- Structure: `{"version": 1, "cases": [...]}`. `input` has `conversation`, `main` (the main conversation's id), `now`
  (RFC 3339, the moment the views are read at), and the hub's wire objects: `todos`, `sessions` (with `state` worked out),
  `interactions` (pending cards), `plans` (by id) and `feed` (the conversation's items).
- `expected` lists row keys in order: `task:<todo id>`, `agent:<machine id>/<session id>`, `plan:<plan id>`,
  `message:<feed item id>`. `needs_you`: asking tasks and Agents first (oldest card first), then plans, then the tasks
  waiting for a decision (the To-dos page's rank, newest first), then message cards. `running`: tasks (the To-dos page's
  rank, newest first), then Agents. `shelved`: folded, not counted.
- `expected.finished`: the Finished rows, task keys in order;
  `expected.finished_new` (optional, absent means none): those of them nobody has opened since they finished, in the
  same order. Finished rows are in no other entry, and the entries' counts do not include them.
- `expected.supervisor_review` (optional, absent means none): the `running` rows that say "Awaiting supervisor
  review", in order: tasks there because their supervisor's review is under way while nothing of them runs or asks.
- `expected.next_actor` (optional): by to-do id, the `next_actor` the manager's projection works out for it from the
  same input ("" for a closed one). The Go test (`server/internal/assistant/todo/projection`
  `entries_fixture_test.go`) answers each, reading a supervisor Agent as gone when its computer does not list it alive,
  and holds each todo's `view` (`section`, `reason`, `next_actor`) to what the projection gives.
  Regenerate a `view` from the projection when the case's input changes; never write one by hand. The one exception is
  the owner's delivery hold, whose holder the row itself does not carry.
- `expected.web_parked` (optional, absent means none; web only): rows from `running` that the web places in its
  separate Parked tray.
- A current replacement waiting without background work on another Agent, an external event, or a transient failure keeps an
  old interruption out of Needs you. `invalid_conversation_waiting_replacement` pins the shared transient-wait case with the
  replacement's own recoverable `turn_error`; `invalid_conversation_unfinished` keeps a permanent error with stale transient
  work interrupted. The waiting fixture's `expected.activity` is null because the replacement has no background work.
- `expected.web_review`: the rows the web lists under Persona
  reviewing, in its order, instead of the `needs_you` or `running` rows above: every task waiting for its supervisor's
  review with nothing of it running or asking, however long it has waited. The web checks `needs_you`, `running` and
  `shelved` without them, and that every `supervisor_review` row is one of them.
- Not covered here: cards of the conversation's own session (they are always Needs you rows and are added by the
  screen), message cards the user put off (`later`), and subtasks.
- Background activity cases additionally carry `expected.activity` keyed by running row: `tasks`, `subagents`,
  `workflows`, and optional `phase` / `progress`; null means no background work. They cover command/Monitor counts,
  workflow summary phase and progress, subagents, mixed counts, a real external wait, user-question precedence,
  hand-opened Agents, and duplicate/non-lead task bindings. Both entry functions derive this from the same wire input.
- All data is made up.
- Run: `cd web && npx vitest run src/lib/assistant-entries.test.ts`; in `server/`,
  `go test ./internal/assistant/todo/projection -run Entries`.
