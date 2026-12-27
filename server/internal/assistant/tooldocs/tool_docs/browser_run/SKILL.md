---
summary: Drive the owner's signed-in ego lite browser tab on a Mac with an async JavaScript script using task and page.
shared_topics:
  - browser-automation
---

# `browser_run`

Use `browser_run(machine, script, timeout_ms?)` to navigate, click, fill forms, or read structured data from the owner's `ego lite` browser on an enabled Mac.

## When to use

- Driving web pages signed in as the owner (`page.goto`, `page.click("@N")`, `page.fill("@N", text)`, `page.snapshot()`, `page.evaluate(fn, arg)`, `task.newPage()`).

## When NOT to use

- **Not before reading the page with `browser_look`**.
- **Not to bypass logins, QR codes, CAPTCHAs, or payments**: stop on that screen and notify the owner.
- **Not to clear cookies, cache, or browser storage**: that signs the owner out everywhere.

## Common pitfalls

- **Not full Playwright**: `page.$` and `page.locator` do NOT exist; use `"@N"` refs from `browser_look` / `page.snapshot()`, CSS/`text=` selectors, or access DOM/`window` inside `page.evaluate(...)`.
- **`script` is the body of an async function**: always `return` a JSON-serializable value.
