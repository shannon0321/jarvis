---
summary: Operate macOS desktop apps via Cua Driver steps or script without stealing focus.
shared_topics:
  - computer-use
---

# `computer_run`

Use `computer_run(machine, steps? | script?, app?, pid?, window_id?, observe?, timeout_ms?)` to drive macOS desktop apps through Cua Driver (or LCU JavaScript where configured).

## When to use

- Running deterministic UI batches (`steps` + `observe: {}`) targeting elements by `element_token` from `computer_state` or `{app, role, name}`.
- Launching apps (`script` with `await cua.launch("AppName")`) or running complex multi-query `cua` scripts.

## When NOT to use

- **NEVER pass `launch_app` inside `steps`**: Cua Driver refuses it (`invalid_batch`); use `script` with `await cua.launch("...")`.
- **NEVER operate System Settings, password prompts, or permission dialogs**: leave those to the owner.
- **Not for web pages when `browser_look`/`browser_run` is available**: prefer browser automation for web UI.

## Common pitfalls

- **Literal app names in `script`**: write literal `cua.getApp("...")` / `cua.launch("...")` calls.
- **`type_text` for symbols, `press_key` for key names/letters/digits** (`return`, `cmd+s`).
- **Protected app refusals**: never retry; give the owner the returned `/screen/<machine_id>` link (View only → Take control).
