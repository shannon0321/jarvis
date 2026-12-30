---
summary: Page kinds, markdown structure, bilingual questions, evidence format, and standing rule creation in knowledge_create.
---

# `knowledge_create`: structure, kinds, and examples

- `kind`: `"person"`, `"team"`, `"project"`, `"service"`, `"repo"`, `"infra"`, `"tool"`, `"runbook"`, `"incident"`, `"decision"`, or `"qa"` (default).
- `domain`: required when multiple domains are registered.
- `markdown`:
  1. `# Title`
  2. Bilingual summary paragraph (Chinese + English).
  3. Concise body with durable facts.
  4. `## Evidence` with date (`YYYY-MM-DD`), kind (`doc`, `code`, `test`, `command`, `live_test`, `user_confirmed`), and concrete proofs.
- `questions`: at least 2 items (at least one Chinese and one English-only) reflecting how future sessions will search for this page.
- **Main standing rules**: include `rule`, `applies_to` (`global`, `repo:ID`, or `dispatch` for a rule only for whoever hands out work), `quote` (owner words or `odc_` ID), `until` (`YYYY-MM-DD` or `none`), and `replaces` (superseded rule page, `same:PAGE`, or `none`). Each rule belongs on its own page. Write the full instruction in `rule`, with multiple sentences or paragraphs when needed.
