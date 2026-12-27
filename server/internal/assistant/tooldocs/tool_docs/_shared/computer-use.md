---
summary: Reading and acting on macOS apps via computer_state and computer_run, element_token targeting, cua.launch, and protected apps.
---

# Desktop automation (`computer_state` and `computer_run`)

Persona controls macOS desktop apps through Cua Driver (or LCU where configured) on Macs with computer use enabled (`machines_list` reports availability and screen permission status).

## Standard loop

1. **Inspect first with `computer_state(machine, app?, pid?, window_id?, query?, screenshot?)`**:
   - Omit `app` to list visible apps, windows, and the display.
   - Pass `app` (name or bundle ID) to inspect its front window's accessibility tree (`[N]` rows) and screenshot. Use `query` to filter large trees.
   - If an app runs multiple processes, Persona lists candidate windows instead of guessing — call again with explicit `pid` or `window_id`.
2. **Act with `computer_run(machine, steps? | script?, app?, pid?, window_id?, observe?, timeout_ms?)`**:
   - Target elements by `element_token: "<snapshot_id>:N"` from the most recent `computer_state` (works reliably even on background apps; tokens expire when that window is read again) or by `{app, role, name}`.
   - Pass `observe: {}` with `steps` to see what changed after the batch.

## Critical pitfalls and refusals

- **Never put `launch_app` in `steps`**: Cua Driver rejects `launch_app` inside `run_steps` (`invalid_batch`). To open an app, pass `script` with `await cua.launch("AppName")`.
- **Literal app names in `script`**: every `cua.getApp("...")` and `cua.launch("...")` call must use a string literal so Persona can verify app permissions.
- **`press_key` vs `type_text`**: `press_key` takes key names (`return`, `escape`, `cmd+s`) and single letters/digits; type punctuation or symbols with `type_text`.
- **Unverified text steps**: background apps may ignore typed keys. Prefer clicking UI buttons by `element_token` and checking `observe: {}` when a step reports `(unverified)`.
- **Protected apps & system prompts**: never drive System Settings, password prompts, or permission dialogs. When a protected-app refusal returns a `/screen/<machine_id>` link, send the owner there (View only → Take control) rather than retrying.
- **Requires an unlocked desktop**: if the desktop is locked or permission is missing, report the exact reason from `machines_list` or the refusal.
