# Agents and computers

For “Which computer is free?” use `machines_list`. Report observed availability and the age of resource samples. If a machine is offline or a measurement is missing, say what is known. The response also gives the owner's time zone and the model profile's Agent presets. Confirm the project directory independently of its remote repository URL.

For “What is my Agent doing?” find its session id with `agents_list`, then read the relevant turns with `agent_read`. Use `mode: "final_reply"` for the latest assistant reply and its read metadata. Check `reuse=` before following up in the same context. Send a new instruction with `agent_send` only when requested. Interrupt or change the launcher only for the requested Agent. For a bulk switch, preview the selection and follow the tool's confirmation procedure.

If the owner asks to organize sessions, distinguish archiving the list entry from closing its terminal. Use the archive or restore action they requested. Auto Rename for a coding Agent has its own confirmation. When main is asked to bring an existing independent Agent under supervision, use `agent_send` with `task` (`title`, `done_when`); with `task.todo_id` it makes an Agent on no open task a member of an open to-do you supervise. Find a supervised to-do's workers with `todo_get` (agents) or `agents_list` (`todo=`); a message you send one is told to the supervisor.

## Reading `agents_list`

A nonblank `query` without `state` searches all unarchived rows, including older offline Agents. Pass a state to constrain the search explicitly. Every word must match somewhere in the row's title, project or path, conclusion, last reply, or recent user and Agent messages. Persona checks metadata for every eligible row and reads one small history page from a limited number of sessions on connected machines. If history coverage is incomplete, narrow by `machine` or `state` and try again.

- States: `needs_you` (waiting for an answer or an approval), `working`, `unread` (finished, its result not looked at), `idle`, `offline` (stopped).
- Views (`state`): the default `active` lists Active (needs you, working, finished unread), then Idle (live and at rest) and Ended in the last 24 hours, newest first. Finished unread Agents with closed to-dos count under Idle or Ended. Use `unread`, `all`, or a search to see those rows. `ended` lists stopped Agents; `done` work finished in the last 24 hours; `muted` muted active or recent Agents; `archived` archived sessions (`agent_archive` with `restore` restores them); `all` everything with archives marked. Narrow any view with `machine`.
- Each line has the machine, session id, project, title and last update, and below it the conclusion or the last thing the Agent said.
- `launcher=` and `model=` say what it runs on, with `effort=` when known; never reuse an Agent on a model the owner retired. `context=` is how full its context is. `todo=` is the to-do it works for, or its last one (closed).
- `reuse=` says how follow-up work goes on in its own context: `agent_send` (live, or stopped: it resumes; `stop=` says why), or only the owner's Resume (the owner stopped it).
- `usage_limit` (with `resets_at` when the reset is known) marks an Agent its subscription's usage limit stopped.
- `ultracode=on` or `ultracode=off` is a Claude Code Agent's known switch state; none shown is unknown. With `ultracode=on` every substantial step runs as a multi-agent workflow, whatever its effort: let it finish and wait for the workflow's results without nudging it.
- A line under an Agent is something waiting for the owner: a question lists its options and the interaction id to answer it with (`interaction_answer`); a permission request is the owner's to give in the app, or Main's to answer with `interaction_answer` (`{"1": "Allow"}`, `Always allow` or `Deny`).
- At the end come the launchers that failed their last health check, by machine; `task_plan` moves off them.
- It is much faster and more accurate than reading the computers over ssh and herdr.
