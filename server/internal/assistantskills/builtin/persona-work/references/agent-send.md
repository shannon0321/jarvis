# Sending to an Agent with `agent_send`

The tool's description holds what every call needs. This page holds the rest: which Agent, resuming, tasks, dialogs, attachments and hand-offs. A refusal says what to change; never send the same call again unchanged.

## Which Agent

- Send only what the owner asked for.
- Follow-up work on what an Agent already did on the same computer and directory goes to that Agent, in its own context. The default `agents_list` lists idle Agents and those that ended in the last 24 hours. Follow the row's `reuse=` and `sandbox=`. A hard read-only sandbox needs a new writable session for coding. With full access, a read-only instruction from the prior task applies to that work. For unrelated work or another computer or directory, start a new Agent. When you cannot tell, ask the owner with your runtime's native question tool.
- For a model the owner wants to replace, pass an approved `model` and optionally `effort` on the same launcher. Passing `text: ""` (or omitting `text`) with `model` and/or `effort` updates an idle running Agent in place without sending a message, starting a turn, or reopening a closed to-do. Main can use this for a supervised worker awaiting model recovery. The card stays with its assigned adjudicator, who can continue after the change. The supervisor can read model and effort with agent_read. A busy Codex queues the input and settings for its next turn. A terminal-only Codex managed in herdr resumes in the same pane and session with those settings once idle. A stopped supported Agent takes the selection on resume.
- A plain message can wait for the Agent's current turn to end. A new assignment can wait for an earlier to-do to close, as described below. Check the receipt for what is waiting.
- An Agent whose context is nearly full runs its own `/compact` before taking the text (Claude Code in Persona's terminals, and Codex). A receipt-only call to a supported node can return as soon as compaction and delivery are queued.
- A branch nothing has started yet starts on its first message.

## A stopped Agent

- A send to a stopped Agent resumes the same session with its context when its stop allows it; the receipt says so.
- Stops that were not the owner's (including quota and capacity errors) allow a resume. The main conversation, acting for the owner, also resumes an Agent that ended without the owner's Stop (`exit`, or `unknown`: it ended on its own). An Agent the owner stopped (`stop=user`) comes back only with the owner's Resume on its terminal page.
- A resumed Agent must be supervised: give `task` (the follow-up's title and done_when) unless it is already on an open task of yours. One exception: in a turn the owner's own message started, the main conversation may resume the owner's own session with no `task` (to wake it and pass on a message): no to-do is made and nothing is supervised, and the answer says so. A supervision turn or another conversation still needs `task`.

## Tasks

- For an existing `task.todo_id`, omit `task.supervisor`: `todo_update` with `supervisor` chooses who supervises a to-do. `true` for a to-do that has no Supervisor Agent sends nothing.
- To give the main conversation's to-do to one executor, interrupt its leader first. Send the assignment to the executor with `task.todo_id` and `task.replace_leader` set to the idle leader's or sole executor's session ID (at least 8 characters, optionally prefixed with `machine/`). This uses the same to-do and leaves the old conversation in the sidebar. The replacement requires an idle or stopped leader with no members or child to-dos. If delivery fails, the replacement remains assigned, so check the receipt before sending again.

- Give `task` when adopting an unsupervised Agent or assigning work to an idle, unassigned Agent. Persona appends its numbered done_when to your `text`: do not repeat them there.
- `title`: a short line, under 20 characters. `done_when`: at most 6 results you can check when it says it is done (a PR merged, a sheet's link, what the live system answers). `check_in`: when to check the new assignment, such as `30m`. The default is 20 minutes.
- For your open task, steer with plain text. Change its criteria with `todo_update` using `id`, the full `done_when` list and `why`. A supervisor can set its next check with `next_check_in` when it sends to a worker.
- `todo_id` (inside `task`): the Agent joins that open to-do, which you supervise, as a member: `title` and `done_when` are its part and the criteria it answers for. When a Supervisor Agent supervises the to-do's own members, the Agent joins them under that one supervisor: tell the supervisor (no `task`) that it has a new member and why. A message to an Agent on a to-do with several members must name the member it is for; the refusal lists them. Work delivered together belongs on one to-do; a part accepted on its own is a piece (`part_of`).
- `task.part_of`: a related task ID for a new assignment. It defaults to this Agent’s last task, including when queued. Use `""` for independent work. The receipt names the parent.
- `supervisor`: `true` gives the new task's request, else the task, a Supervisor Agent. `false` or omitted changes nothing: the task goes by its request (see "Who supervises" in [Planning tasks](task-plan.md)).
- A plain message (no `task`) to an Agent whose last task of yours is closed reopens that to-do, and the answer says so. New work comes with `task`, not as a plain message.
- Naming the Agent's current to-do again (`task.todo_id`, alone or with its current title, done_when, part_of and supervisor) sends `text` as a plain message, and `check_in` moves its next check. To change the existing criteria, use `todo_update`.
- To give the same Agent a new assignment while it works on a task you supervise, omit `task.todo_id`. The receipt names the new to-do and the earlier one it waits behind. The Agent receives the assignments in order as earlier to-dos close. Close the queued to-do to withdraw it before dispatch. The receipt confirms the queue entry, so let Persona deliver it automatically.
- If the Agent works on a task you cannot supervise, a new assignment is refused. A refusal's text explains why, and its structured receipt may include an error code and a localized reason. If delivery is unconfirmed, check the Agent before sending the same words again.
- Omit `task` for a reply, a nudge or a decision.

## Interrupting

- To stop an active turn and keep the conversation, call `agent_send` with `interrupt: true` and omit `text` (empty or whitespace-only text also works). Use `session_id` in Main Chat. Supervisors use the worker's `todo_id` and identify its member when needed. Pending messages are cancelled before the turn stops. The receipt gives the count when messages were cancelled. Stopping works without a new model request or transcript message.
- Include `text` with `interrupt: true` only when you want to send a new instruction after interrupting. The work already done remains. Interrupt takes no `task`, `handoff`, `model`, `effort` or `attachments`.

## Conversations

`session_id` may be an assistant conversation from `agents_list` (`kind: "conversations"`): the message goes through the relay, wakes it, and quotes the owner's message that started your current turn if there is one. It takes only `text`.

## Dialogs and closing

- A notice that Enter alone closes ("Enter to continue", no options) is closed before the text goes in. Any other dialog in the Agent's terminal refuses the send (`dialog_open`). A permission prompt or a picker is the owner's: tell them, or answer it with `interaction_answer` when `agents_list` lists its interaction id.
- Only `/exit` or `/quit`, alone and without attachments, stops a running Agent and keeps its tab. The Agent of another conversation's task is closed with the owner's controls, not by this conversation.

## Attachments

`attachments` are the pictures and files the owner sent in this turn, by number in the order sent (1 is the first), at most 8. Persona finds their paths (a Persona upload, a Claude Code `images/` path, or this Antigravity session's `.user_uploaded/` path), copies them to the Agent and appends them to its message with the mentions updated. A number the turn has no attachment for is refused, and a turn the owner did not start has none.

## Hand-offs

`handoff` hands a to-do you supervise, whose Agent has stopped (`todo_id`), to a running Agent of another open supervised to-do (`receiving_todo_id`, with this call's `session_id`), to check its result: `head` is the full commit ID, `check` what to check (at most 200 characters) and `until` a deadline (a duration such as `36h`, or an RFC 3339 time, from 1 minute to 30 days ahead). It goes without `task`. Once the node acknowledges the message, the originating to-do waits for the receiving Agent's result.
