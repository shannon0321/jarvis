---
summary: Detailed field rules, brief construction, hierarchy (part_of/group), continuous roles, and concrete JSON examples for task_plan.
---

# `task_plan`: fields, brief rules, and examples

## Before planning

- Check `machines_list` for an online computer whose `machine_policy` allows the launcher and directory.
- Resolve a repository only when the work involves one. The owner's explicit repo URL or path wins. A repository saved on a to-do (`todo_get`) is a reference, never authorization or a checkout path.
- Persona reads from the turn whether the owner requested the work and dispatches directly without a manual Start card; a notification or inference supplies no owner authorization.

## Field reference

- `part_of` (top-level): links every task in the batch under one parent (`todo_` ID or new goal title). For a fix, release, or verification of earlier work, pass the earlier task's `todo_` ID so Persona attaches to (and reopens if needed) its parent.
- `group` (top-level): requires an open root `todo_` ID in `part_of` or, from Main, a goal title. Creates or reuses a topic group (`goal → group → task`), even for one task. Passing a group ID in `part_of` attaches directly.
- `title`: short label in the owner's language (narrow screens truncate long titles). Never include model names, machine names, or reply text.
- `prompt`: complete assignment (goal, owner bounds, facts the Agent cannot discover itself). Persona appends `done_when` and framework rules once.
- `done_when`: 1–6 checkable outcomes in the owner's language (<=300 chars each). For read-only tasks, state read-only bounds in `prompt` and what evidence the answer must include. For continuous/standing roles, word `done_when` as continuous ("Iterate in rounds until the owner ends this; each round delivers only what changed, verified, and a round with nothing new is one line saying so").
- `todo_id`: continue a to-do owned or supervised by this conversation, including accepted tasks and failed starts. The task keeps its ID and record. Persona reuses its Agent when possible and hands the record to a replacement when needed.
- `agent`: who does it. A `todo_` ID names the Agent that did that to-do, a session ID any Agent, and `new: <why>` a new one. Leave it out for a new subject: Persona starts a new Agent, unless a free one knows the subject, and then you choose. With `todo_id`, the Agent joins that to-do while its own Agent works (`done_when` then names the criteria it answers for, such as `"#2"`), and takes it over when that one rests. See the `dispatch-shapes` topic for review rounds.
- `after`: prerequisite `todo_` IDs or 1-based batch slots (`"#1"`–`"#8"`). Persona queues dependent tasks in FIFO order until prerequisites finish.
- `related_to` (Main only): link tasks sharing business scope, code, or rollout coordination using existing `todo_` IDs or `"#1"`–`"#8"`, and explain the coordination boundary in each prompt.
- `supersedes`: existing `todo_` ID that this replacement closes.
- `resources`: up to 8 named leases (`{"key": "repo:main", "mode": "exclusive" | "shared"}`) to serialize shared branches or scarce resources.
- `supervisor`: `true` shares an existing Supervisor Agent on the parent or attaches one; omit/`false` follows the nearest explicit choice. Set `true` for 3+ subtasks, multi-repo/iterative work, or standing roles.
- `on_done`: `"wake"` wakes the parent conversation when a subtask closed by a Supervisor Agent finishes.
- `attachments`: 1-based indices (up to 8) of files/images the owner sent in the current turn; Persona copies them to the target computer and rewrites mentions. Refused if absent or not an owner-started turn.

## Good examples

Read-only investigation reviewed by Main:

```json
{
  "tasks": [
    {
      "title": "Login timeout cause",
      "prompt": "Find why logins time out after the last deploy. Read server logs and recent commits; change nothing.",
      "done_when": ["Names the root cause and introducing commit SHA"],
      "machine": "devbox",
      "cwd": "~/src/shop"
    }
  ]
}
```

Multi-repo goal under one Supervisor Agent with topic grouping and staged dependency:

```json
{
  "part_of": "Login token format",
  "group": "Parser changes",
  "tasks": [
    {
      "title": "Update server token parser",
      "prompt": "Update token parsing and unit tests in server/auth.",
      "done_when": ["Auth unit tests pass", "Commit SHA reported"],
      "machine": "devbox",
      "cwd": "~/src/server",
      "supervisor": true
    },
    {
      "title": "Update web client parser",
      "prompt": "Update client token decoding after server contract lands.",
      "done_when": ["Web typecheck and auth tests pass"],
      "machine": "devbox",
      "cwd": "~/src/web",
      "after": ["#1"]
    }
  ]
}
```

Follow-up by the Agent that did the earlier task:

```json
{
  "tasks": [
    {
      "title": "Fix the login timeout",
      "prompt": "Fix the cause you found and add a regression test.",
      "done_when": ["The new test fails without the fix and passes with it"],
      "machine": "devbox",
      "agent": "todo_0123456789abcdef"
    }
  ]
}
```

## Anti-patterns to avoid

- Scattering 3 parallel top-level `task_plan` calls without `part_of` and trying to regroup later.
- Using `a2a_create` for a coding or audit deliverable that needs `done_when` and `task_review`.
- Leaving out `cwd` when dispatching to a specific repository checkout.
- Re-sending an identical refused plan instead of fixing the field named by the refusal.
