---
summary: Inspect online computers, resource samples, launchers, machine_policy, screen/browser controls, timezone, and model tiers.
---

# `machines_list`

Use `machines_list` to inspect connected computers, available launchers, `machine_policy` rules, `model_profile` tiers, desktop/browser extension status, and the owner's timezone.

## When to use

- Before calling `task_plan` to pick a valid `machine` ID, check `machine_policy` (allowed/denied launchers, directories, trust), and select a `tier` (pass `include_models: true` to see each tier's concrete launcher and model).
- Answering "Which computer is free?" or checking whether computer use / browser automation / screen permission is ready on a Mac.

## When NOT to use

- **Not to find active Agents**: use `agents_list`.
- **Not to run commands or check git status on a machine**: use `machine_exec`.

## Common pitfalls

- **Samples older than 30s are stale**: report only observed availability and sample age; if offline or unmeasured, state what is known.
- **Do not infer project checkouts from repo URLs**: verify `cwd` explicitly.
- **Pass `include_models: true`** whenever you need to compare exact models/launchers behind `model_profile` tiers.
