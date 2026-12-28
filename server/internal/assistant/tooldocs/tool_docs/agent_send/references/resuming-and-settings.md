---
summary: Resuming stopped Agents with a message, moving a task's next check, and model/effort updates.
---

# `agent_send`: resuming and settings

## Resuming

- A stopped Agent on your open task resumes with its context when allowed (`exit`, quota, capacity). An Agent the owner stopped (`stop=user`) can only be resumed by the owner.
- A resumed Agent must be supervised, so one on no open task of yours comes back through `task_plan` with `agent`. The exception is Main waking the owner's own session during an owner-started turn: no to-do is created.
- An Agent near context capacity runs `/compact` before taking your message; check the receipt for queued status.
- **`next_check_in`** (such as `30m`) moves the next check of the task you supervise once the message went. A supervisor Agent names that task by `todo_id`, and the Agent by `session_id` if several work on it.

## Updating `model` and `effort` in place

- Pass owner-approved `model` and/or `effort` on the same launcher with empty/omitted `text` to update an idle running Agent in place without sending a message, starting a turn, or reopening a closed to-do.
- Busy Codex sessions queue the settings for the next turn; stopped supported Agents apply them on resume.
