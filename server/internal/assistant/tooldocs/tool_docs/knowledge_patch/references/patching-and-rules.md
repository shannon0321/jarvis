---
summary: Atomic edit operations, optimistic-lock ref handling, standing rule fields (replaces/quote/byte budget), and disputes in knowledge_patch.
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

- `rule`: one crisp sentence stating the enforceable rule. Standing rules share a strict total byte budget injected into Agent prompts — keep each rule concise and put background/examples in the page body.
- `applies_to`: `"global"` or `"repo:<ID>"`.
- `quote`: the owner's exact words or decision card ID (`odc_...`). Never fabricate a quote.
- `until`: `"YYYY-MM-DD"` expiry date or `"none"`.
- `replaces`: the superseded rule page path, `"same:<PAGE>"`, or `"none"`. Always retire replaced rules so stale rules do not consume rule budget or contradict new ones.

## Flagging errors (`dispute`)

- Pass `ref` and `dispute` **alone** (no `edits`) to flag a wrong claim. When a non-Main session disputes a standing rule page, Persona automatically escalates the dispute through supervision to Main.
