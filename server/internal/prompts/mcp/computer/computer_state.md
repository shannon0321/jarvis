See one of the user's Macs through Cua Driver: with `app` (a name or bundle id), that app's front window as an accessibility tree plus a screenshot; without it, the apps and windows on screen plus the display. Tree rows are `[N]`: act on one in computer_run with `element_token` "<snapshot_id>:N" (valid until that window is read again; a token click works even in a background app). A long tree is cut: narrow it with `query`. An app running as several processes is not guessed: the result lists their windows, so call again with `pid` or `window_id`. Needs an unlocked desktop. If asked to allow an app, the user answers in Persona.

```json
{
  "type": "object",
  "required": ["machine"],
  "properties": {
    "machine": {
      "type": "string",
      "description": "machine id or name"
    },
    "app": {
      "type": "string",
      "description": "app name or bundle id; omit for the whole screen"
    },
    "pid": {
      "type": "integer",
      "description": "that process's window, when the app has several processes"
    },
    "window_id": {
      "type": "integer",
      "description": "that window (from a candidates list or the whole screen's)"
    },
    "query": {
      "type": "string",
      "description": "keep only tree rows containing this (case-insensitive)"
    },
    "screenshot": {
      "type": "boolean",
      "description": "default true; false returns the tree only"
    }
  }
}
```
