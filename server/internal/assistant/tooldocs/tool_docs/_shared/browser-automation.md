---
summary: Driving ego lite on a Mac with browser_look and browser_run, @N refs, evaluate limits, login gates, and profile safety.
---

# Browser automation (`browser_look` and `browser_run`)

Persona drives the owner's signed-in `ego lite` browser on a Mac where the browser extension is enabled (`machines_list` shows browser status).

## Standard loop

1. **Read first with `browser_look(machine, full?)`**: returns the current tab's URL, title, an accessibility snapshot with `[ref=N]` markers, and a screenshot. Use `full: true` to inspect beyond the current viewport.
2. **Act with `browser_run(machine, script, timeout_ms?)`**: `script` is the body of an async JavaScript function with `task` (this conversation's persistent browser workspace) and `page` (tab `p1`) in scope. Return a JSON-serializable value.
3. **Prefer `@N` refs from snapshots**: use `await page.click("@12")` or `await page.fill("@15", "text")` from the latest `browser_look` or `await page.snapshot()`.

## Available `page` / `task` API (not full Playwright)

- Supported: `page.goto(url)`, `page.snapshot()`, `page.click(target)`, `page.fill(target, text)`, `page.press(key)`, `page.waitForURL(...)`, `page.waitForSelector(...)`, `page.title()`, `page.url()`, `page.evaluate(fn, arg)`, `page.keyboard.type(...)`, `page.mouse.click(x, y)`, and `task.newPage()`.
- Targets: `"@N"` snapshot refs, `text=...`, or CSS selectors.
- **Not supported**: `page.$`, `page.locator`, and full Playwright locators. Access raw DOM or `window` strictly inside `page.evaluate(...)`.

## Safety boundaries and pitfalls

- **Never clear cookies, cache, or browser storage** for the profile — it signs the owner out of all sites.
- **Stop at login, QR code, CAPTCHA, or payment screens**: leave the browser on that screen and ask the owner to complete it directly. Never attempt to bypass anti-bot or login gates.
- **Write actions** may trigger an owner confirmation card; do not retry a refusal.
- **Wait for live data**: after `page.goto`, wait for the expected selector or content before snapshotting or concluding a live UI check.
