---
summary: Create a new verified knowledge page (or standalone standing rule page in Main) with evidence and bilingual recall questions.
shared_topics:
  - standing-instructions
---

# `knowledge_create`

Use `knowledge_create` to add a new verified page to the knowledge base after confirming via `knowledge_search` that no matching page already exists. In Main, a new owner standing rule gets its own page.

## When to use

- Capturing durable architecture facts, runbooks, incident lessons, or decisions backed by real evidence (`doc`, `code`, `test`, `command`, `live_test`, or `user_confirmed`).
- In Main only: recording a new owner standing rule (`rule`, `applies_to`, `quote`, `until`, `replaces`).

## When NOT to use

- **Not when an existing page covers the topic**: update it with `knowledge_patch` instead of creating duplicates.
- **Not for secrets, tokens, or ephemeral task logs**.

## Common pitfalls

- **Required structure in `markdown`**: start with `# Title`, a bilingual (Chinese + English) summary paragraph, the body, and a `## Evidence` section listing `YYYY-MM-DD`, source kind (`doc|code|test|command|live_test|user_confirmed`), and supporting facts.
- **Required `questions`**: at least 2 recall questions — minimum one Chinese and one English-only, phrased in the page's own terms.
- **If an earlier call's outcome is unclear**: search/read the page before retrying to avoid duplicate pages.
- **Standing rule hygiene (Main)**: write the full instruction in `rule`, including conditions and exceptions that Agents must apply. Name any superseded rule in `replaces` and remove duplicates from About me.
