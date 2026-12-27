---
summary: Assigning tasks, joining an existing todo_id, queueing next work, replacing leaders, resuming stopped Agents, and model/effort updates.
---

# `agent_send`: tasks, resuming, queueing, and model updates

## Choosing and resuming an Agent

- Check `agents_list` (`reuse=`, `sandbox=`, `model=`, `todo=`) before sending.
- A hard read-only sandbox requires a new writable session (`task_plan`) for coding; full access can continue coding after a prior read-only prompt.
- A stopped Agent resumes with its context when allowed (`exit`, quota, capacity). An Agent stopped by the owner (`stop=user`) can only be resumed by the owner.
- A resumed Agent must be supervised (`task` required unless already on your open task), except Main waking the owner's own session during an owner-started turn without `task` (no to-do created).
- An Agent near context capacity runs `/compact` before taking your message; check the receipt for queued status.

## Assigning work (`task`)

- **New task on an idle/unassigned Agent**: pass `task: {title, done_when, check_in?, part_of?, supervisor?}`. `title` should be short (<20 chars) in the owner's language; `done_when` holds up to 6 checkable outcomes; `check_in` defaults to `20m`.
- **Queueing next work on your busy Agent**: omit `task.todo_id`; Persona queues the new to-do behind the active one and delivers assignments in FIFO order as earlier to-dos close. Close the queued to-do to withdraw it.
- **Joining an existing open supervised to-do (`task.todo_id`)**: adds the Agent as a member sharing that to-do's `done_when`. Omit `task.supervisor` (change supervision via `todo_update`). When a Supervisor Agent supervises that to-do, also notify the supervisor (plain `agent_send`, no `task`) why the new member joined. Messages to multi-member to-dos must identify the target member.
- **Re-naming the Agent's current `todo_id`**: sends `text` as a plain steering message (and `check_in` updates its next check).
- **Replacing a leader/sole executor (`task.replace_leader`)**: interrupt the idle/stopped leader first, then pass `task.todo_id` and `task.replace_leader` (`[machine/]session_id`, 8+ chars) to move the to-do to the executor while leaving the old conversation in the sidebar. Requires no members or child to-dos.
- **`task.part_of`**: defaults to the Agent's last task (including queued ones); pass `""` explicitly for unrelated independent work.
- **Supervisors (`next_check_in`)**: a supervisor Agent's `agent_send` takes `todo_id` (and `member` if several) plus optional `next_check_in` to adjust its next check timer.

## Updating `model` and `effort` in place

- Pass owner-approved `model` and/or `effort` on the same launcher with empty/omitted `text` to update an idle running Agent in place without sending a message, starting a turn, or reopening a closed to-do.
- Busy Codex sessions queue the settings for the next turn; stopped supported Agents apply them on resume.
