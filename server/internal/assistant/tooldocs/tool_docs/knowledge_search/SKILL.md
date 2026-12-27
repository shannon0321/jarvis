---
summary: Search the Persona knowledge base by question, stable names, or identifiers before reading or creating pages.
shared_topics:
  - standing-instructions
---

# `knowledge_search`

Use `knowledge_search(query, limit?)` to find relevant decisions, runbooks, architecture notes, and owner rules in the knowledge base.

## When to use

- Before changing an unfamiliar subsystem, following a standing workflow, or creating a new knowledge page (to avoid duplicates).
- Searching by stable names, entity IDs, repo names, and bilingual terms (`limit` defaults to 5, max 20).

## When NOT to use

- **Not to rely on search snippets alone**: always call `knowledge_read` on the matching path before acting on a page's rules or facts.
- **Not to browse every file blindly**: prefer targeted `knowledge_search` over `knowledge_scan` unless auditing catalog structure.

## Common pitfalls

- **Include both Chinese and English terms + stable identifiers** (repo names, tool names, decision IDs) in `query` for high recall.
- **Recheck live facts**: knowledge pages record what was verified at a past date; re-verify volatile live state (ports, running processes, current main SHA) directly.
