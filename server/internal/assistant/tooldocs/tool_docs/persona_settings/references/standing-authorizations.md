---
summary: Safely reading, updating, and revoking assistant.standing_authorizations in Main.
---

# `persona_settings`: standing authorizations

`assistant.standing_authorizations` lets Main replace the owner's standing authorization list at its current revision (changes apply immediately and return `before → after`).

- Each grant specifies: `machine_id`, absolute `directory`, `actions` (`merge`, `push`, `deploy-test`, `deploy-production`, `send`, `delete`, `spend`), `conditions`, the owner's verbatim `quote`, `source`, and `reversible`.
- **Always call `get` first**: preserve unchanged grants by keeping their existing IDs.
- **Editing vs revoking**: to modify a grant, omit its old entry and add the updated grant without an ID; to revoke one, submit the list without it.
- **Strict honesty rules**:
  - Never invent or paraphrase a `quote`, and never widen a grant's machine, directory, or action scope beyond what the owner explicitly authorized.
  - Only independently verifiable conditions may auto-answer on the owner's behalf. Tool permission prompts are never auto-approved without matching declared `effects` and scope.
