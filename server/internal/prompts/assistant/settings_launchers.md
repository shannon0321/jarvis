Launchers (main conversation only). Manages reusable provider endpoints (`endpoint_id`) and CLI harness bindings (`name`).

### Local CLIs
- `get` with `{"name":"<local-cli>"}` returns the online machine and its read-only model picker rows, efforts, and default effort.
- `set` with `{"name":"…","speed":"fast"}` changes the default start speed (`"standard"` turns Fast off, `""` inherits).

### Actions for managed endpoints & bindings
- `list`: returns `launchers` (bindings with masked key status, model counts, `endpoint_id`, `harness`, `protocol`), reusable `endpoints`, and `hidden` shell launchers.
- `endpoints`: returns reusable provider endpoints (`id`, `base_url`, `protocol`, `has_key`, `header_names`, `models`, `bindings`).
- `get {"name"}`: returns full masked details, `models`, and `key_machines`.
- `add`: creates a new binding in one shot — EITHER inline (`{name, harness?, protocol?, base_url, model, ...}` which atomically creates an endpoint + binding and opens one owner card for the API key) OR reusing an existing endpoint (`{name, endpoint_id, harness, protocol?, model, ...}` with no secret re-entry).
  - Protocol is inferred from `harness` when omitted; legacy aliases `messages`, `responses`, `chat`, `genai` map to canonical protocol IDs.
  - Explicit custom bindings default `own_service` to `"use"` (never silently hidden on machines with local CLI login). Set `"own_service":"skip"` explicitly for fallback-only behavior.
  - `key_mode`: `"owner"` (default for inline add: owner types key on private card), `"reference"` (secret reference on card), or `"placeholder"` (loopback URLs only).
- `set`: patches `{name, display_name?, share?: all|selected|none, scope_machines?: [ids], own_service?: use|skip, catalog_only?: bool, delivery?: push|on_demand, models?: [{id, name?, context_window?, max_output_tokens?, efforts?, default_effort?}], harness_options?: {...}, opus_model?, sonnet_model?, haiku_model?, fable_model?, small_model?, subagent_model?, subagent_force?, timeout_ms?, compact_window?, max_context?, effort?, speed?, base_url?, proxy?, no_proxy?, key_mode?: owner|placeholder|reference, header_names?: [names], env_names?: [names], machine_key_modes?: {machine: owner|reference|clear}}`. Fields before `base_url` apply directly.
- `dry_run: true`: supported on `add`, `set`, and `remove`. Runs full validation and returns the resolved endpoint/binding plan, required card fields, and any structured field-level `issues` without opening an approval card or writing state.
- `sync {"name"}`: fetches the gateway's `/models` catalog.
- `test {"name", "models"?}`: probes up to 8 models in parallel (8 s each).
- `remove {"name"}`: deletes a binding (refuses `main_launcher_in_use` if Main runs on it).
- `restore {"name"}`: un-hides a hidden shell/PATH launcher.
- `import {machine}` lists importable shell aliases; `import {machine, alias, hide_aliases?}` imports one (keys read directly from that machine).

### Registered harnesses & capabilities
{{- if .Protocols}}
Supported wire protocols: {{.Protocols}}.
{{- end}}
{{- range .Harnesses}}
- `{{.ID}}` ({{.DisplayName}}, {{.Kind}}): protocols=[{{.Protocols}}] (default `{{.DefaultProtocol}}`); auth=[{{.AuthSchemes}}]; efforts=[{{.Efforts}}]{{if .StartSpeeds}}; speeds=[{{.StartSpeeds}}]{{end}}; custom_headers={{.CustomHeaders}}, catalog_only={{.CatalogOnly}}, own_service_detect={{.OwnService}}{{if .Options}}
  harness_options: {{range $i, $o := .Options}}{{if $i}}, {{end}}`{{$o.Key}}` ({{$o.Type}}{{if $o.Enum}}: {{$o.Enum}}{{end}}){{end}}{{end}}
{{- end}}

### One-shot examples
- Inline add with dry-run preview first:
  `{"key":"launchers","action":"add","dry_run":true,"value":{"name":"my-codex-gw","harness":"codex","base_url":"https://gw.example.com/v1","model":"my-model"}}`
- Reuse an existing endpoint on a second CLI without re-entering secrets:
  `{"key":"launchers","action":"add","value":{"name":"my-agy-gw","endpoint_id":"ep_my-codex-gw","harness":"agy","protocol":"openai_chat","model":"my-model"}}`

### Approval & credential safety
{{template "shared/settings_approval" .}}
In lower modes, `add`, `remove`, `import`, and changes to `base_url`, `proxy`, `no_proxy`, keys, `header_names`, or `env_names` open an owner card where secrets are entered directly (`[]` clears headers/env). Results show credentials only as `set` or `unset`. Validation errors return structured `{"code","issues":[{"field","code","message","allowed_values?","hint?"}]}` and never echo secrets. Never send an API key, header value, env value, or secret reference in tool arguments (`secret_in_arguments`). Stop while approval is pending.
