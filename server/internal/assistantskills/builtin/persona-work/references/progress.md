# Progress and follow-up

Find the task with `todo_list`, read it with `todo_get` and, if needed, use `agent_read` for the linked Agent. Read an Assistant conversation with `agent_read` (`conversation`). Report what is done, what is blocked and any decision needed, using the returned links. A status question can usually be answered without sending a new message.

When an Agent reports, update its criteria, dates or notes with `todo_update` and review verified results with `task_review`. Share new instructions with the existing Agent via plain `agent_send`. Respect the conversation's supervision role.

For a progress report, use the available work-log progress card if one is provided. Otherwise give one line per piece of work with results, current work or blockers, and what the owner needs to do, starting with what needs the owner.
