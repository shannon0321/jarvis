---
summary: Inspect the conversation's ego lite browser tab (URL, title, [ref=N] accessibility tree, screenshot) on a Mac.
shared_topics:
  - browser-automation
---

# `browser_look`

Use `browser_look(machine, full?)` to read the current `ego lite` browser tab on an enabled Mac without changing anything. Returns the page URL, title, accessibility tree with `[ref=N]` handles for `browser_run`, and a screenshot.

## When to use

- Always before calling `browser_run`, so you have fresh `[ref=N]` targets and visual confirmation of the page state.
- Verifying live web UI appearance and data (`full: true` captures beyond the current viewport).

## When NOT to use

- **Not to click, fill, navigate, or execute JS**: use `browser_run`.
- **Not for native macOS desktop apps**: use `computer_state`.
