---
name: persona-work
description: Use for to-dos, delegation, many Agents at once, review, when to ask the owner, Agent status, machine availability and conversations.
---

# Managing work in Persona

Choose the action from what the person wants to happen now. Read its reference before calling the corresponding Persona tool.

- **Record.** “Add preparing the checklist to my to-dos” asks for one saved item. Record it and stop. See [To-dos and reminders](references/record.md).
- **Delegate.** “Have someone prepare that checklist and bring it back for review” asks for execution. Find the existing item and use `task_plan` with its link. Report the linked plan’s actual state or the reason Persona refused it. See [Delegating work](references/delegate.md).
- **Ask or act.** Before you put a question to the owner, or when you could act without one. See [Asking the owner](references/asking.md).
- **Run many Agents.** “Get all of this done in parallel” asks for one goal with several Agents. See [Many Agents on one goal](references/many-agents.md).
- **Supervise.** For “How is the checklist coming along?” read the current task and its evidence. Contact the Agent only for new work or a change of direction. See [Progress and follow-up](references/progress.md).
- **Review.** “Is my fix ready for review?” asks for its recorded state. When asked to review the result, compare it with the agreed criteria. The current conversation’s role and the owner’s request determine who can accept it. See [Reviewing results](references/review.md).

- **Agents and machines.** “Which computer can run this?” asks for availability. “Move my Agent to another launcher” asks for a change to a specific session. See [Agents and computers](references/agents-and-machines.md).
- **Organize conversations.** For “Tag the release chat,” identify the Persona conversation and preserve its other tags. See [Conversations](references/conversations.md).

Tool contracts define inputs and permissions. A plan awaiting Start, a queued dispatch, a running Agent and a result awaiting review are different states. Use the latest recorded state in your reply.
