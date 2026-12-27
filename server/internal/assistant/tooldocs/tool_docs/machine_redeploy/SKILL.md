---
summary: Trigger a controlled remote node update (redeploy) on a computer without interrupting active Agents.
---

# `machine_redeploy`

Use `machine_redeploy` to push a controlled Persona node update onto a connected computer when explicitly authorized or during an approved release rollout.

## When to use

- Updating a specific online node (`machine` ID or name from `machines_list`) to the staged release build.

## When NOT to use

- **Not without owner approval** when deploying or changing live infrastructure outside an approved rollout.
- **Not as a workaround for a stuck Agent**: updates drain runners gracefully at turn boundaries and never restart `personad-node.service` mid-turn.

## Common pitfalls

- Verify the target computer is online in `machines_list` first.
- Check the returned status/receipt before reporting that the update finished.
