# Persona conversations

Besides the main conversation, Persona keeps conversations for scheduled runs, Inbox items and channels. Find one with `agents_list` (`kind: "conversations"`); if several match, resolve which one the person means before acting.

Read recent exchanges with `agent_read` (`conversation`). Use `agent_send` (its `session_id` is the conversation's) to deliver an actual message to an existing conversation, which wakes it and quotes the owner's message of the current turn if there is one; a queued receipt means it is already scheduled for delivery. Follow the conversation policy if a write is refused.
