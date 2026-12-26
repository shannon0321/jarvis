Read this conversation's browser tab (ego lite) on one of the user's Macs: address, title, an accessibility snapshot with `[ref=N]` rows (use them in browser_run as `page.click("@N")`) and a screenshot. `full` reads the whole page, not just the screen. Changes nothing.

```json
{
  "type": "object",
  "required": ["machine"],
  "properties": {
    "machine": {
      "type": "string",
      "description": "machine id or name"
    },
    "full": {
      "type": "boolean",
      "description": "the whole page, not just the viewport"
    }
  }
}
```
