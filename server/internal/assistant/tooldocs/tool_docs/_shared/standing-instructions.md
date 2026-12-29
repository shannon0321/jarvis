---
summary: Routing lasting owner directives to standing rules, About me, to-dos, knowledge pages, or standing authorizations without duplicates.
---

# Where lasting instructions go

Store each directive in exactly one place so rules never drift or bloat per-turn context.

| What the owner says | Where it goes |
| --- | --- |
| "From now on, always …" | A standing rule via `knowledge_create` or `knowledge_patch` (`rule`, `applies_to`, and their words or `odc_` ID in `quote`). Persona injects active rules into Agents automatically. |
| Who they are, how they like replies formatted | About me (`persona_settings` key `assistant.notes`). Every request carries it, so keep it short. |
| A new direction or scope change for one active goal | `done_when` or `notes` on that to-do (`todo_update`), plus a 1-line `agent_send` if an Agent is actively running without a supervisor watch. |
| A verified fact about a system, repo, person, or runbook | A knowledge page (`knowledge_create` / `knowledge_patch`). |
| Approval ahead of time for a class of irreversible actions | A standing authorization (`persona_settings` key `assistant.standing_authorizations`). |

## Hygiene rules

- **Keep one copy.** When an About me preference becomes a standing rule, remove it from `assistant.notes`.
- **Retire superseded rules explicitly.** When a new standing rule replaces an older one, name the superseded page in `replaces` (`same:PAGE` or the replaced rule page path) so only the current rule is handed out.
- **Write the full instruction in `rule`.** Include conditions and exceptions that Agents must follow. Use the page body for rationale and evidence.
- **Never store credentials or raw task logs in knowledge pages.**
