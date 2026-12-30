---
summary: Push notifications, Inbox briefing rows, state carryover, and recurring work attached to a supervised to-do.
---

# `schedule_followup`: delivery, Inbox rows, and supervised to-dos

- **Notifications (`push`)**: assistant chats deliver through normal turn-end notifications. For `agent_target`, `push: "asked"` pushes done reports/final replies and `push: "every"` notifies on every run. An Agent's question or blocker goes to the main conversation.
- **Inbox (`inbox`)**: defaults to `"off"`; set `"every"` ONLY when the owner explicitly asked for an Inbox row per run (e.g. a daily briefing).
- **State across fresh runs**: when `fresh_each_run: true`, save compact carryover notes with `schedule_state_set` using the run key printed in the prompt.
- **Supervised to-do (`todo_id`)**:
  - Allowed only on approved recurring schedules advancing a to-do supervised by this conversation (refused on one-offs).
  - Starting on run 2, Persona monitors progress (new Agent replies, non-wait tool calls, criterion updates, or reports) and asks the owner to change approach or keep waiting after prolonged stalls.
- **Hop-chain reset**: scheduled wakes reset a conversation's message hop chain at most once every 10 minutes.
