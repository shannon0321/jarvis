---
summary: Read the full JSON Schema, core usage rules, and level-2 reference topics for any authorized Persona tool.
---

# `tool_info`

Use `tool_info(name, topic?)` to inspect the full JSON Schema, core rules, boundaries, pitfalls, and deep reference topics for **any** tool authorized in your current session (both eager tools declared up front and lazy tools behind `persona_call`).

## Two-level usage

1. **Level 1 — `{"name": "<tool>"}` (omit `topic`)**:
   - Returns the tool's exact role-scoped JSON Schema, its core guide (`when to use`, `when NOT to use`, `common pitfalls`), and its `Topics` directory.
2. **Level 2 — `{"name": "<tool>", "topic": "<topic>"}`**:
   - Returns the full reference document for that topic (detailed field rules, good/bad JSON examples, refusal conditions, and troubleshooting).

## When to use

- Before calling an unfamiliar lazy tool or a complex eager tool (`task_plan`, `task_review`, `agent_send`, `persona_settings`, `watch_register`, `knowledge_patch`).
- Before running multi-Agent coordination, reviewing deliveries, updating standing rules, or deciding whether to ask the owner.
- After a tool refusal, to check exact field constraints and examples.

## Notes

- Purely read-only and strictly scoped to your session's authorized tools (owner-disabled or unauthorized tools are never leaked).
- To list available tool names, call `persona_call {}`.
