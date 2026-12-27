---
summary: Find coding Agents or Persona conversations, inspect states, reuse hints, waiting cards, and unhealthy launchers.
shared_topics:
  - conversations
---

# `agents_list`

Use `agents_list` to discover coding Agents (`kind: "agents"`, default) or Persona assistant conversations (`kind: "conversations"`).

## When to use

- Checking whether a warm/idle Agent already exists in the target computer and directory before calling `task_plan`.
- Finding active, waiting (`needs_you`), unread, ended, or archived Agents and their `session_id` / `interaction_id`.
- Getting a combined overview of Agents, open to-dos, and computers in Main (`include_status: true`).
- Finding Persona conversations (`kind: "conversations"`).

## When NOT to use

- **Not to check computer resources, policies, or model tiers**: use `machines_list`.
- **Not to read an Agent's full reply or tool calls**: use `agent_read`.
- **Not to mix agent filters with `kind: "conversations"`**: `state`, `machine`, and `include_external` are agent-only; `include_archived` and `limit` are conversation-only.

## Common pitfalls

- **Default `state: "active"`** shows `needs_you`, `working`, `unread` (open to-dos), `idle`, and `ended` in the last 24h. Finished unread Agents on closed to-dos appear under Idle or Ended — use `state: "unread"`, `"all"`, or a `query` to find them.
- **Check `reuse=` and `model=` before reusing**: `reuse=agent_send` can continue directly; `stop=user` requires the owner's Resume button; never reuse an Agent on a retired model.
- **Respect `ultracode=on`**: let multi-agent workflows finish without nudging.
- **Faster and cleaner than SSH/herdr**: always prefer `agents_list` over shelling into a machine to hunt for sessions.
