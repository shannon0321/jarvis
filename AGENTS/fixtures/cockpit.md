# cockpit

Fixture directory `spec/fixtures/cockpit/`.

`rail.json` is one invented day of work with a row for every state the cockpit's rail draws: thirteen tasks in progress (one a
parent with five subtasks, six that wait for the owner), five that wait, six closed today, four reminders, one of them
due. The Agent of the parent's finished subtask is still at work. The seven kinds of question they wait for stand in the tray
over the message box (`asked`). It also has an Agent for each way the rail stands beside one, with transcripts long enough to
read. The hub's wire objects are under the names its routes give them; `rail` lists each zone's task ids and `agents` names the
Agent for each case.

Its transcripts have what a hub sends: ids of the form `todo_…`, the `source` of a relayed or supervision message, and the
`work_receipt` of a call that handed work out. Four tasks stand at the four sights of a review: `todo_verify` (its Agent
says it is done), `todo_deploy` (sent back), `todo_plan` (its supervisor found all of it met) and `todo_search` (accepted);
`todo_retry` was handed in again after round 1.

What goes wrong is written as a hub writes it, or the page's faults do not show: a start that failed is open (`start_failed_at`
beside `start_error`, no `done_at`), a turn that broke off leaves the model service's own error as the Agent's `turn_error` and
`last_text`, and a terminal that waits for a code has its card, its Agent `needs_you` and `blocked`.

| Time | Reads as |
| --- | --- |
| `now-20s`, `now+40m`, `now+7d` | that long before or after the moment it is read (`s`, `m`, `h`, `d`) |
| `now+1d@09:00` | that day, at nine, in the reader's time zone |
| `today-35m` | 35 minutes ago, but never before today began |

So nothing in it goes stale. People in it are the literal `@reviewer` or a team; repositories are under
`github.com/example`.

`handed_over.json` is a failed start and an interrupted run that the owner gives to Main with the page's button: the
`message` the page sends, and the to-do's row of `GET /api/v1/todos` while it asks the owner (`asks`), while Main has it
(`with_main`) and once it failed again (`asks_anew`). The rows are recorded, never written: the manager's own test takes
the message through its turns and holds the rows to what the route lists (`UPDATE_GOLDEN=1 go test ./internal/assistant -run
OwnerGivesMain` writes them), and the page sends that message and is shown those rows (`HandOver.test.tsx`).

`asked_owner.json` is a task whose Agent asks what only the owner can decide: what Main is `told`, its `request` to the owner,
and the to-do's row while the owner has the question (`asked`), while Main takes in the answer (`answered`), once Main left the
task without a next step (`left`) and once asking Main again changed nothing (`given_up`). It is recorded the same way
(`-run QuestionTheOwnerHas`), and the line of Main's turn is drawn over each row (`SupervisionReportCard.test.tsx`).

`room_work.json` is what the pages of two members of a group read, at every change, while the host's assistant works on a
call: its owner's (`ours`) and a colleague's (`theirs`). The rooms' own test records it from installations that talk to each
other (`UPDATE_GOLDEN=1 go test ./internal/assistant/rooms -run TakesThePlaceOfTheAssistantAtWork`), and the shared chat is
shown those pages one after the other (`chat.test.tsx`). `room_work_behind.json` is what a colleague's page reads while files
come ahead of the reply, one with each call (`-run ReplyLeftForTheNextCall`).

Read by the web (`web/src/test-support/cockpit-fixture.ts`): `rail-fixture.test.tsx` files every row in its zone through the
real rail. A new state of the rail gets its row here first. A preview server can serve it as it is.
