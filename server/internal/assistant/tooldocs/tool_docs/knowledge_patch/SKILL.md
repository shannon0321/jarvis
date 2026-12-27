---
summary: Atomically update an existing knowledge page, manage standing rules (Main), or flag wrong claims with dispute.
shared_topics:
  - standing-instructions
---

# `knowledge_patch`

Use `knowledge_patch` to atomically edit an existing knowledge page using its versioned `ref` from `knowledge_read`, or to flag a wrong claim (`dispute` alone). In Main only, `knowledge_patch` also updates or replaces owner standing rules (`rule`, `applies_to`, `quote`, `until`, `replaces`).

## When to use

- Correcting outdated facts, appending verified evidence, or updating a section of an existing page (`edits`).
- Updating the page's bilingual `summary` whenever edits change what the page claims.
- Flagging an inaccurate claim or contested standing rule without editing (`dispute` alone — non-Main disputes on standing rules escalate through supervision to Main).
- In Main only: adding, updating, or superseding a standing rule (`rule` + `applies_to` + `quote` + optional `until` / `replaces`).

## When NOT to use

- **Not to create a brand-new page**: use `knowledge_create` (after verifying with `knowledge_search` that no page exists).
- **Not to store credentials, secrets, or raw task logs**.
- **Not to modify a standing rule from a non-Main session**: only Main writes standing rules; Workers/Supervisors use `dispute` to flag conflicts.

## Common pitfalls

- **Always read fresh `ref` first** (`knowledge_read`), and re-read on optimistic-lock conflict.
- **Three edit shapes**: `{old, new}` (`old` must match uniquely), `{section, text}` (empty `text` deletes the section), or `{section, append}`.
- **Standing rule hygiene (Main)**: keep `rule` to one short enforceable sentence (respecting the standing rule byte budget); pass `replaces` (`same:PAGE` or the superseded rule page path) when retiring an old rule; remove duplicated lines from About me (`assistant.notes`).
- **`dispute` goes alone**: do not combine `dispute` with `edits`.
