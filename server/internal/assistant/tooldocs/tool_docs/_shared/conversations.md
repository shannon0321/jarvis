---
summary: Finding, reading, and messaging Persona assistant conversations (scheduled runs, Inbox items, channels) vs coding Agents.
---

# Persona conversations

Besides the main conversation, Persona keeps assistant conversations for scheduled runs, Inbox items, and external channels.

- **Find conversations**: call `agents_list` with `kind: "conversations"` (optional `query`, `include_archived`, `limit`). If several match, clarify which one before acting.
- **Read a conversation**: call `agent_read` with `conversation: "<id>"` (instead of `session_id`).
- **Send to a conversation**: call `agent_send` with `session_id` set to the conversation ID and `text` only (no `task`, `handoff`, `model`, `effort`, or `attachments`). The relay wakes the conversation and quotes the owner's message from your current turn if one exists; a queued receipt means delivery is scheduled. Follow any conversation-policy refusal rather than retrying.
- **Archiving**: `agent_archive` applies to coding Agent sessions only, never Persona conversations.
