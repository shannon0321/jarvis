Drive the browser (ego lite) on one of the user's Macs, signed in as them: `script` is the body of an async JavaScript function with `task` (this conversation's task space, kept between calls) and `page` (its tab p1); `return` JSON. `page`: goto, snapshot() (text with `[ref=N]`), click("@N"), fill("@N", text), press, `text=…` or CSS targets, waitForURL, waitForSelector, title, url, evaluate(fn, arg), keyboard.type, mouse.click; `task.newPage()`. Not full Playwright: no `page.$` / `page.locator`; use `@N` refs from `page.snapshot()`, CSS/text selectors, or reach DOM/`window` only inside `page.evaluate(...)`. A screenshot comes back with the result; read a page with browser_look first. Never clear the whole profile's cookies, cache or storage (it signs the user out everywhere). Stop and tell the user at a sign-in, captcha or payment. Writes may need confirmation.

```json
{
  "type": "object",
  "required": ["machine", "script"],
  "properties": {
    "machine": {
      "type": "string",
      "description": "machine id or name"
    },
    "script": {
      "type": "string",
      "description": "the body of an async function; task and page are defined; return a JSON value"
    },
    "timeout_ms": {
      "type": "integer",
      "description": "default 60000, max 120000"
    }
  }
}
```
