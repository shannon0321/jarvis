---
summary: Set context capacity and the automatic compaction trigger, check inheritance and verify native limits.
---

# Context limits

Use positive integer token counts. For a model that supports these values, a request can include

```json
{"context_policy":{"context_window_tokens":600000,"auto_compact_tokens":480000}}
```

`context_window_tokens` selects total capacity. Output reserves can reduce usable space. `auto_compact_tokens` sets the normal trigger within that space. A runtime may also compact earlier for other reasons.

## Choose the scope

- For `task_plan`, set the policy on each task. A worker inherits missing fields from its task. A supervisor resolves its own tier. For `a2a_create`, set it on the call.
- Each missing count comes from the matching tier, the launcher's model override, the launcher default, then the catalog. With no value the runtime chooses.
- For an existing Agent, omit the policy to preserve its binding. Send approved changes with `agent_send` only when the Agent is stopped and has no queued work or pending interactions. Keep the change separate from interrupts, assignments and handoffs.
- For defaults, use `persona_settings` with `describe` and `get` first. Check `model_profiles.tiers`, the relevant `models.<use>` key or `launchers`. A launcher can also set `model_context_policies` keyed by model ID. Omitting the object keeps the saved overrides. Supplying it replaces them, so include each override to keep. An empty object restores inheritance. Changing a default leaves active sessions alone.

## Verify the result

Check the source of each field. A saved value or an accepted launch proves only the request. Wait for native usage from the same binding. Compare the effective trigger and usable window. Main uses its own rollover line. If the state is `awaiting_confirmation`, report what is still unknown. For `mismatch`, inspect the actual limit before changing anything. Never resend an accepted message to check a limit.

| Refusal | Next step |
| --- | --- |
| `context_policy_unsupported` | Check which controls the selected runtime offers. |
| `context_policy_out_of_range` | Use the reported range or window choices and leave room for output. |
| `context_policy_unverified` | Check the current model and launcher version before requesting an override. |
| `context_policy_requires_rebind` | Wait for a safe stopped session. Leave running work alone. |
| `context_policy_stale_binding` | Read the current binding and catalog again before preparing a change. |
