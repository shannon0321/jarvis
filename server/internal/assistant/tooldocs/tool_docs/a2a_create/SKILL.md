---
summary: Spawn a peer Agent session for peer-to-peer collaboration (not a substitute for task_plan deliverables).
shared_topics:
  - context-policy
  - dispatch-shapes
---

# `a2a_create`

Use `a2a_create` to start a peer Agent session for ad-hoc collaboration or specialized sub-work when you need direct peer messaging (`a2a_send` / `a2a_read`) rather than a supervised to-do.

## When to use

- Spawning a peer helper from a Worker or collaborating session when no warm peer exists (`a2a_sessions` first).
- Pass `context_policy` only for approved token overrides on the new peer. Each omitted count inherits independently.
- Running bounded peer collaboration with explicit `scope` and `deliverable`.

## When NOT to use

- **NEVER use bare `a2a_create` in Main/Supervisor for tracked deliverables or read-only review/audit tasks that need a to-do, `done_when`, supervision, or review**: use `task_plan` instead!
- **Not when a warm peer already has the right context**: find it with `a2a_sessions` and message it with `a2a_send`. The reviewer of the last round checks the fixes; start a new one only for the final commit.

## Common pitfalls

- **Defaults**: inherits your computer, directory, launcher, model, and effort; targeting another `machine_id` requires an explicit absolute `cwd`.
- **Prefer a `tier`**: inspect available tiers with `a2a_sessions(presets: true)`. Unless you are Main, `launcher` must match the Agents' launcher or an active tier's launcher.
- **Fanout cap**: defaults to 4 active children; pass `fanout_limit` (5–16) only when deliberately orchestrating a wider fanout.
- **Standalone wake vs task-ledger supervision**: when Main starts a standalone peer via `a2a_create`, Persona arms a completion watch that wakes Main when that peer's first turn ends; however, bare peer sessions have no to-do ledger, `done_when` review, or approval authority (peers cannot approve for the owner or supervisor).
