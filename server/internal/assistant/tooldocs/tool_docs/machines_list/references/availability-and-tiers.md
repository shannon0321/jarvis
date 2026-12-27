---
summary: Reading machine_policy, model_profile tiers, resource sample staleness, and Mac screen/browser readiness in machines_list.
---

# `machines_list`: availability, policies, and tiers

- `include_models: true`: adds each `model_profile` tier's exact launcher, model, and usage guidance so you can pick the right `tier` (or verify `<launcher>/<model>` availability) for `task_plan`.
- **Resource samples**: CPU/memory/load samples older than 30 seconds are stale; report sample age honestly.
- **`machine_policy`**: lists allowed/denied launchers, directories, tags, trust (`work` vs personal), and workspace hints. Respect these before dispatching to avoid refusals.
- **Mac controls**: shows whether computer use (Cua/LCU) and browser (`ego lite`) are enabled, the live `/screen/<machine_id>` link (or why it cannot open), and Persona Screen's macOS permission state.
- **`timezone`**: the owner's IANA timezone used by schedules and reminders.
