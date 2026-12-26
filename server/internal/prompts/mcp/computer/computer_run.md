Act on one of the user's Macs through Cua Driver in one call: `steps` (in order, stopping at the first failure) or `script` (JavaScript). Apps act in the background without taking focus.
- steps: `[{"click": {"app": "Calculator", "role": "button", "name": "7"}}, {"press_key": {"app": "Calculator", "key": "return"}}]`. Actions: click, double_click, right_click, set_value {value}, type_text {text}, press_key (a key name or cmd+s; type symbols with type_text), hotkey {keys}, scroll, drag, move_cursor. Target by role/name or `element_token`; `observe: {}` returns what changed. Open an app with script `cua.launch`.
- script: the body of an async function using `cua`: `const app = await cua.getApp("Calculator"); await app.click({role: "button", name: "7"}); return (await app.query({role: "statictext"}))[0].value;`; also `app.typeText`, `app.pressKey`, `app.waitFor`, `app.getState`. Name every app with a literal `cua.getApp("…")` or `cua.launch("…")`.
Background apps may ignore typed keys: click buttons and check with observe. Read with computer_state first when unsure. Never operate System Settings or permission and password prompts: the user does those. Writes may need the user's confirmation; do not retry a refusal. On an LCU machine `script` is LCU's JavaScript.

```json
{
  "type": "object",
  "required": ["machine"],
  "properties": {
    "machine": {
      "type": "string",
      "description": "machine id or name"
    },
    "steps": {
      "type": "array",
      "items": {
        "type": "object"
      },
      "description": "Cua run_steps steps"
    },
    "app": {
      "type": "string",
      "description": "default app for steps that name none"
    },
    "pid": {
      "type": "integer",
      "description": "steps' default process, for an app with several"
    },
    "window_id": {
      "type": "integer",
      "description": "steps' default window"
    },
    "observe": {
      "type": "object",
      "description": "what changed after the steps (get_window_state options; {} for defaults)"
    },
    "script": {
      "type": "string",
      "description": "Cua run_script JavaScript"
    },
    "timeout_ms": {
      "type": "integer",
      "description": "script wall time, default 30000, max 120000"
    }
  }
}
```
