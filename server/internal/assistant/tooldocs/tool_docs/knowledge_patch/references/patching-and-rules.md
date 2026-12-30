---
summary: Atomic edit operations, optimistic-lock ref handling, standing rule fields and provenance, and disputes in knowledge_patch.
---

# `knowledge_patch`: edits, standing rules, and disputes

## Atomic `edits`

- `ref` (required): versioned ref (`path@hash`) from `knowledge_read`. On conflict, call `knowledge_read` again and reapply against the latest content.
- `edits`: array of operations applied atomically:
  - `{"old": "<unique exact substring>", "new": "<replacement>"}`
  - `{"section": "<Exact Heading>", "text": "<new section body>"}` (set `"text": ""` to delete the section)
  - `{"section": "<Exact Heading>", "append": "<text to append under heading>"}`
- `summary`: bilingual (Chinese + English) summary shown in search results — update whenever your edit changes key facts.
- `verify`: recall questions that must find this page; `topics`: extra search terms.

## Standing rules (Main only)

- `rule`: the complete instruction Agents must apply. Include its conditions and exceptions, with multiple sentences or paragraphs when needed. Use the page body for background and evidence.
- `applies_to`: `"global"`, `"repo:<ID>"`, or `"dispatch"` for a rule only for whoever hands out work (Main and supervisors).
- `quote`: the owner's exact words or decision card ID (`odc_...`). Never fabricate a quote.
- `until`: `"YYYY-MM-DD"` expiry date or `"none"`.
- `replaces`: the superseded rule page path, `"same:<PAGE>"`, or `"none"`. Always retire replaced rules so stale rules stop being handed out.

## Flagging errors (`dispute`)

- Pass `ref` and `dispute` **alone** (no `edits`) to flag a wrong claim. When a non-Main session disputes a standing rule page, Persona automatically escalates the dispute through supervision to Main.
