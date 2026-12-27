---
summary: Read macOS visible apps/windows or one app's accessibility tree ([N] tokens) and screenshot via Cua Driver.
shared_topics:
  - computer-use
---

# `computer_state`

Use `computer_state(machine, app?, pid?, window_id?, query?, screenshot?)` to inspect the desktop or a specific macOS app's front window via Cua Driver without changing anything.

## When to use

- Listing visible apps and windows (omit `app`) or inspecting one app's accessibility tree and screenshot (pass `app` name or bundle ID) before calling `computer_run`.
- Filtering large accessibility trees with `query` or disambiguating multi-process apps with `pid` / `window_id`.

## Common pitfalls

- **Use returned `element_token` (`"<snapshot_id>:N"`) in `computer_run`**: tokens remain valid until that window is read again and work reliably on background apps.
- **Requires an unlocked desktop** and Persona Screen permission (check `machines_list` if refused).
