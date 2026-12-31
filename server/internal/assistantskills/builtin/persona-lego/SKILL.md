---
name: persona-lego
description: Use to connect an MCP tool end to end, shape what a kind of Agent may use, or add a lifecycle or Inbox rule from one request, checked first.
---

# Build it end to end

Turn one request into the smallest working settings change yourself. Never ask the owner to type paths, ports, machine IDs, URLs, or JSON.

Pick the smallest part: a rule that wakes no model before one that does, and a derived role extending `worker` with only what the job needs. For each key you change, call `persona_settings` with `action: "describe"`, then `get`.

1. **Inspect and launch locally yourself.** Check `machines_list`, `persona_settings` (`action: "get"` on `mcp_sources`, `tool_policy`, `hooks`), and `machine_exec` on the target computer. For an Android phone, enable Persona's built-in `android` capability instead of hand-wiring an external script or standalone server. For a custom local MCP server on a personal computer, start and verify it passwordless on loopback (`127.0.0.1` or `[::1]`) yourself.
2. **Probe the live catalog.** Call read-only `persona_settings {"action": "probe", "key": "mcp_sources", "value": {…}}` (or `id` for an approved unpaused local source) to get exact `raw` and `wire_name` entries (`raw` goes in `read_only_tools`; `wire_name` goes in `tool_policy` and `hooks.match.tool_names`). If `probe` reports `connection_refused`, start the local server and re-probe; if `http_401_auth_required`, restart passwordless on loopback or configure auth. Classify tools conservatively into three tiers (allow harmless reads without a card, deny destructive or batch calls, keep remaining writes gated by `approval: "ask"` or `ask_owner` hooks). Treat `read_only_hint` as advisory only — never blindly trust it (keep file-writing snapshot or screenshot calls gated).
3. **Dry run, self-fix, and apply one atomic `lego_bundle`.** Run `persona_settings {"action": "set", "key": "lego_bundle", "value": {…}, "dry_run": true}` and fix every validation issue and warning yourself; never show the owner a failing change. Then apply once without `dry_run`:
   - In `bypassPermissions`, untainted Main applies any bundle directly with **0 cards** unless new secret input is needed. Untrusted input requires owner approval. Check `requires_approval` in the dry run.
   - In lower modes, a verified owner turn can onboard a passwordless personal-node loopback source directly with limited grants and declarative hooks. Other sources normally need approval. Use `secret_refs` for an existing vault reference such as `op://Vault/Item/field`. Keep secrets and references out of plain env and headers.
   - Only a brand-new external secret uses `secret_env` or `secret_headers` for a **1-field masked card** where the owner types only that secret.
4. **Smoke test live and deliver a 3-line summary.** Call one harmless read-only tool through `persona_call` (when `main` is granted the source; otherwise verify the returned `discovered_tools` receipt) to confirm the live source works. Reply in three short plain-language lines:
   - The source name and computer display name,
   - The exact `read_only_tools` allowed without a card and how many write tools stay gated behind owner approval,
   - One sentence showing how to undo the change with the returned `revert_token`.

Copy and adapt a recipe from [references/recipes.md](references/recipes.md). Its names are made up: replace every one.
