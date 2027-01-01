---
summary: Choosing machines, tiers, model overrides (<launcher>/<model>), effort, placement policies, and launcher health failover.
---

# `task_plan`: machines, models, tiers, and placement

## Machine selection and policy

- Pass a `machine` ID from `machines_list`.
- Check each computer's `machine_policy` (allowed/denied launchers, directories, tags, trust level, and workspace hints) before planning so dispatch is not refused.
- Avoid launchers listed as unhealthy at the bottom of `agents_list` / `machines_list`; Persona automatically avoids failed launchers when choosing defaults.

## Selecting `tier`, `model`, and `effort`

- **`tier` (default choice)**: pick an Agent preset from `machines_list` (`model_profile.tiers`, pass `include_models: true` to see each tier's launcher, model, and guidance). A tier sets launcher, model, effort, speed, and permission mode together.
  - Start bounded single-file work below the usual tier when available, open-ended investigations at the usual tier, and large multi-Agent refactors at the highest suitable tier.
  - For rework, raise `effort` before jumping to a higher tier.
- **`model` and `effort` overrides**: set them ONLY when the owner explicitly named a model, launcher, or effort. Leave unknown overrides empty.
- **`<launcher>/<model>` syntax**: when the owner specifies a launcher (with or without a model), encode it in `model`:
  - `"<launcher>/<model>"` (for example `"codex/gpt-5"` or `"agy/gemini-pro"`): pins both launcher and model.
  - `"<launcher>/"` (trailing slash, empty model): pins the launcher and uses its default model.
  - Main may name any launcher configured on `machine`, even one no tier references.
- The shared worker tier's `supervisor-<tier>` comes first, then `supervisor`, then the most common worker launcher, model and effort. The earliest worker breaks ties. Only an exact match names a preset.
- A subtask with a paired supervisor preset shares the parent's supervisor when its launcher, model and effort match that preset. Otherwise Main keeps it. The receipt names the current supervisor for each task.

## Failed starts and retries

- If a start fails, check the refusal reason or task card; the owner can retry from the task card with an alternative launcher.
- To retry a failed-start to-do from Main/Supervisor without creating a duplicate, call `task_plan` with `todo_id` pointing to that to-do.
