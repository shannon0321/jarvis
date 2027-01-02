-- Model A reusable provider endpoints and pluggable CLI harness bindings.
CREATE TABLE IF NOT EXISTS provider_endpoints (
    id TEXT PRIMARY KEY,
    display_name TEXT NOT NULL DEFAULT '',
    base_url TEXT NOT NULL DEFAULT '',
    protocol TEXT NOT NULL DEFAULT '',
    protocol_routes_json TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(protocol_routes_json)),
    auth TEXT NOT NULL DEFAULT '',
    key_sealed TEXT NOT NULL DEFAULT '',
    headers_sealed TEXT NOT NULL DEFAULT '',
    env_sealed TEXT NOT NULL DEFAULT '',
    proxy TEXT NOT NULL DEFAULT '',
    no_proxy TEXT NOT NULL DEFAULT '',
    timeout_ms INTEGER NOT NULL DEFAULT 0,
    models_json TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(models_json)),
    preset TEXT NOT NULL DEFAULT '',
    source TEXT NOT NULL DEFAULT '',
    via_machine TEXT NOT NULL DEFAULT '',
    standalone INTEGER NOT NULL DEFAULT 0 CHECK (standalone IN (0, 1)),
    created_at TEXT NOT NULL DEFAULT (persona_now()),
    updated_at TEXT NOT NULL DEFAULT (persona_now())
) STRICT;

CREATE TABLE IF NOT EXISTS harness_bindings (
    name TEXT PRIMARY KEY,
    display_name TEXT NOT NULL DEFAULT '',
    endpoint_id TEXT NOT NULL REFERENCES provider_endpoints(id) ON DELETE RESTRICT,
    harness TEXT NOT NULL,
    protocol TEXT NOT NULL DEFAULT '',
    default_model TEXT NOT NULL DEFAULT '',
    default_effort TEXT NOT NULL DEFAULT '',
    default_speed TEXT NOT NULL DEFAULT '',
    args_json TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(args_json)),
    context_policy_json TEXT NOT NULL DEFAULT 'null' CHECK (json_valid(context_policy_json)),
    model_context_policies_json TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(model_context_policies_json)),
    catalog_json TEXT NOT NULL DEFAULT 'null' CHECK (json_valid(catalog_json)),
    harness_options_json TEXT NOT NULL DEFAULT '{}' CHECK (json_valid(harness_options_json)),
    share TEXT NOT NULL DEFAULT '',
    scope_machines_json TEXT NOT NULL DEFAULT '[]' CHECK (json_valid(scope_machines_json)),
    delivery TEXT NOT NULL DEFAULT '',
    own_service TEXT NOT NULL DEFAULT '',
    created_at TEXT NOT NULL DEFAULT (persona_now()),
    updated_at TEXT NOT NULL DEFAULT (persona_now())
) STRICT;

CREATE INDEX IF NOT EXISTS idx_harness_bindings_endpoint_id ON harness_bindings(endpoint_id);
