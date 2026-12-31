---
summary: Managing launchers (add/set/sync/import/restore) and model use bindings (models.<use>) in persona_settings.
---

# `persona_settings` launchers, tiers and model uses

## Local launchers (Main only)

Use `{"action":"get","key":"launchers","value":{"name":"codex"}}` for the local CLI catalog. The result names the online computer and lists model IDs with supported efforts and default effort where available.

## Agent presets (`model_profiles.tiers`)

Set one `tier`, a list of `tiers`, or `all: true` with optional `except`. For example, `{"action":"set","key":"model_profiles.tiers","dry_run":true,"value":{"all":true,"except":["review"],"model":"example","effort":"high"}}` previews a single atomic edit. Supply `profiles` to limit it to those profile IDs. With `apply_to_idle_sessions: true`, the saved edit also moves idle sessions bound to changed tiers in the active profile.

## Managed launchers (`key: "launchers"`, Main only)

Use on a direct owner request. `list` / `get` lists providers and catalog counts; pass `value: {"name": "example"}` for a single `get`, `sync`, or `remove`. `sync` fetches the gateway model list and merges it without wiping saved entries on failure.

- `add`: requires `name`, `base_url`, and `model`, plus optional `display_name`, `agent`, `kind`, `api`, `auth`, and scope options (`share: "selected"` defaults `own_service` to `"use"`). The owner enters the API key on the native card; use `key_mode: "placeholder"` only for loopback gateways ignoring credentials.
- For `set`, pass `name` and only the fields that change. `display_name`, `catalog_only`, `share` (`all`, `selected`, `none`), `scope_machines`, `own_service` (`skip`, `use`), `delivery` (`push`, `on_demand`), `models`, tier models and `timeout_ms` apply immediately.
- Use `context_policy` and `model_context_policies` for future starts. See the shared `context-policy` topic for inheritance and verification.
- Untainted Main in `bypassPermissions` changes gateways and imports directly. Use the masked card for new keys, references, header values and environment variables. Untrusted input always needs approval.
- `restore`: un-hides a hidden shell launcher.
- `import`: `{"machine": "..."}` lists importable shell aliases on that computer; adding `alias` (and optional `hide_aliases`) imports one using the key from that computer.
- Never put credentials in chat or tool arguments; wait for the card result.

## Model uses (`models.<use>`)

- Keys include `models.assistant`, `models.assistant.main`, `models.agent.new`, `models.kb`, etc.
- `get` returns the effective binding, revision, inheritance state, and compatible `provider_ids`. Use `describe` for the provider catalog.
- With `set`, send only the fields that change (`provider`, `model`, `effort`, `permission_mode`, and `context_policy` where offered). Use `null` to clear a field or `inherit: true` to restore inheritance. Changing `provider` clears the previous model, effort, permission mode and context policy. Setting `permission_mode: "bypassPermissions"` needs approval unless Main already runs in that mode on an untainted turn.
- `test` takes a listed provider ID to verify connectivity without saving.
- `model_config.kb` keeps its legacy form (`set` and `test` take one provider ID from `purpose.provider_ids`).
