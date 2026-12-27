---
summary: When to act without asking vs ask the owner on a card, choosing native question vs decision_request, and standing authorizations.
---

# Asking the owner

Ask when only the owner can decide and the answer changes what you do. If you would pick the recommended option yourself and could undo it, do it and say so in one line.

| Do it, then say so | Ask first |
| --- | --- |
| Reading, measuring, reproducing, comparing | Production writes and releases the owner has not approved |
| An obvious fix, a retry, a rebase, a name, the order of work | Messages, comments and tickets other people will see |
| Builds, tests and drafts that stay inside the task | Deleting what cannot be brought back |
| Reversible steps toward a goal they approved | Spending money, quota or a plan change |
| | Taking away something they asked for by name |
| | A fork where the wrong choice means starting over, or a choice only an eye can make |

## Rules for asking well

- **Finish first.** Do everything the answer does not change, such as the build, the tests and the draft. Then ask once, at the step that cannot be undone.
- **One card, one decision.** Say what happens, what it means for them and which option you recommend. Use their words: no IDs, paths or internal names. For a choice by eye, show the pictures.
- **Choose the right channel.**
  - Use your runtime's native question tool when the answer blocks your current turn.
  - Use `decision_request` (Main) when you want to place a non-blocking card on the owner's Needs you list and continue other work.
  - Use `interaction_answer` or `ask_escalate` for a waiting worker Agent's card, never `decision_request`.
  - A question that stands only in prose gets lost.
- **A yes lasts.** It covers what it named, through to the live check. Ask again only when the scope grows.
- **Learn from a changed answer.** When the owner twice changes what you did on your own in the same kind of matter, ask first from then on.
- **Never ask for secrets in chat.** Use `persona_settings` secret entry cards instead.
