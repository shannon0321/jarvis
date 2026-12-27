---
summary: Read a knowledge page or exact section and obtain its revision-bound ref for patching or pagination.
shared_topics:
  - read-pagination
  - standing-instructions
---

# `knowledge_read`

Use `knowledge_read(ref, section?, cursor?)` to read a knowledge page (or one exact heading) and retrieve the revision-bound `ref` required by `knowledge_patch`.

## When to use

- Reading the full text or a targeted `section` of any page found via `knowledge_search` or referenced in your context.
- Getting a fresh revision-bound `ref` (`path@sha256`) right before calling `knowledge_patch` (or after a patch conflict).
- Paginating a long page using the returned `cursor`.

## When NOT to use

- **Not to search by topic**: find candidate paths with `knowledge_search` first.

## Common pitfalls

- **`section` must match the exact heading text** (check `outline` in the first page response).
- **Use the returned versioned `ref`** when calling `knowledge_patch` or continuing with `cursor`.
- **Recheck live facts** when the response flags stale verification dates or changed symbols.
