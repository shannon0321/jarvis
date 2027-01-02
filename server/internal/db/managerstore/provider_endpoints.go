package managerstore

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db"
)

// ErrEndpointInUse refuses deleting a provider_endpoints row while one or more harness_bindings still reference it.
var ErrEndpointInUse = errors.New("provider endpoint is referenced by existing bindings")

// ProviderEndpointRow maps directly to the Manager's provider_endpoints table.
// KeySealed, HeadersSealed, and EnvSealed are registered in db.sealedTables for key rotation.
type ProviderEndpointRow struct {
	ID             string
	DisplayName    string
	BaseURL        string
	Protocol       string
	ProtocolRoutes json.RawMessage
	Auth           string
	KeySealed      string
	HeadersSealed  string
	EnvSealed      string
	Proxy          string
	NoProxy        string
	TimeoutMS      int
	ModelsJSON     json.RawMessage
	Preset         string
	Source         string
	ViaMachine     string
	Standalone     bool
	CreatedAt      time.Time
	UpdatedAt      time.Time
}

// HarnessBindingRow maps directly to the Manager's harness_bindings table.
type HarnessBindingRow struct {
	Name                     string
	DisplayName              string
	EndpointID               string
	Harness                  string
	Protocol                 string
	DefaultModel             string
	DefaultEffort            string
	DefaultSpeed             string
	ArgsJSON                 json.RawMessage
	ContextPolicyJSON        json.RawMessage
	ModelContextPoliciesJSON json.RawMessage
	CatalogJSON              json.RawMessage
	HarnessOptionsJSON       json.RawMessage
	Share                    string
	ScopeMachinesJSON        json.RawMessage
	Delivery                 string
	OwnService               string
	CreatedAt                time.Time
	UpdatedAt                time.Time
}

const providerEndpointCols = `id, display_name, base_url, protocol, protocol_routes_json, auth,
	key_sealed, headers_sealed, env_sealed, proxy, no_proxy, timeout_ms, models_json,
	preset, source, via_machine, standalone, created_at, updated_at`

const harnessBindingCols = `name, display_name, endpoint_id, harness, protocol, default_model, default_effort,
	default_speed, args_json, context_policy_json, model_context_policies_json, catalog_json,
	harness_options_json, share, scope_machines_json, delivery, own_service, created_at, updated_at`

func scanProviderEndpoint(row db.Row) (ProviderEndpointRow, bool, error) {
	var r ProviderEndpointRow
	var routes, models string
	var standalone int
	err := row.Scan(
		&r.ID, &r.DisplayName, &r.BaseURL, &r.Protocol, &routes, &r.Auth,
		&r.KeySealed, &r.HeadersSealed, &r.EnvSealed, &r.Proxy, &r.NoProxy, &r.TimeoutMS, &models,
		&r.Preset, &r.Source, &r.ViaMachine, &standalone, &r.CreatedAt, &r.UpdatedAt,
	)
	if errors.Is(err, db.ErrNoRows) {
		return ProviderEndpointRow{}, false, nil
	}
	if err != nil {
		return ProviderEndpointRow{}, false, err
	}
	r.Standalone = standalone != 0
	r.ProtocolRoutes = json.RawMessage(routes)
	r.ModelsJSON = json.RawMessage(models)
	return r, true, nil
}

func scanHarnessBinding(row db.Row) (HarnessBindingRow, bool, error) {
	var r HarnessBindingRow
	var args, cp, mcp, cat, opts, scope string
	err := row.Scan(
		&r.Name, &r.DisplayName, &r.EndpointID, &r.Harness, &r.Protocol, &r.DefaultModel, &r.DefaultEffort,
		&r.DefaultSpeed, &args, &cp, &mcp, &cat,
		&opts, &r.Share, &scope, &r.Delivery, &r.OwnService, &r.CreatedAt, &r.UpdatedAt,
	)
	if errors.Is(err, db.ErrNoRows) {
		return HarnessBindingRow{}, false, nil
	}
	if err != nil {
		return HarnessBindingRow{}, false, err
	}
	r.ArgsJSON = json.RawMessage(args)
	r.ContextPolicyJSON = json.RawMessage(cp)
	r.ModelContextPoliciesJSON = json.RawMessage(mcp)
	r.CatalogJSON = json.RawMessage(cat)
	r.HarnessOptionsJSON = json.RawMessage(opts)
	r.ScopeMachinesJSON = json.RawMessage(scope)
	return r, true, nil
}

func upsertProviderEndpointTx(ctx context.Context, tx *db.Tx, r ProviderEndpointRow) error {
	standalone := 0
	if r.Standalone {
		standalone = 1
	}
	_, err := tx.Exec(ctx, `INSERT INTO provider_endpoints (`+providerEndpointCols+`) VALUES (
		$1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19
	) ON CONFLICT (id) DO UPDATE SET
		display_name = excluded.display_name,
		base_url = excluded.base_url,
		protocol = excluded.protocol,
		protocol_routes_json = excluded.protocol_routes_json,
		auth = excluded.auth,
		key_sealed = excluded.key_sealed,
		headers_sealed = excluded.headers_sealed,
		env_sealed = excluded.env_sealed,
		proxy = excluded.proxy,
		no_proxy = excluded.no_proxy,
		timeout_ms = excluded.timeout_ms,
		models_json = excluded.models_json,
		preset = excluded.preset,
		source = excluded.source,
		via_machine = excluded.via_machine,
		standalone = MAX(provider_endpoints.standalone, excluded.standalone),
		updated_at = excluded.updated_at`,
		r.ID, r.DisplayName, r.BaseURL, r.Protocol, jsonText(r.ProtocolRoutes, "{}"), r.Auth,
		r.KeySealed, r.HeadersSealed, r.EnvSealed, r.Proxy, r.NoProxy, r.TimeoutMS, jsonText(r.ModelsJSON, "[]"),
		r.Preset, r.Source, r.ViaMachine, standalone, r.CreatedAt.UTC(), r.UpdatedAt.UTC(),
	)
	return err
}

func upsertHarnessBindingTx(ctx context.Context, tx *db.Tx, r HarnessBindingRow) error {
	_, err := tx.Exec(ctx, `INSERT INTO harness_bindings (`+harnessBindingCols+`) VALUES (
		$1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19
	) ON CONFLICT (name) DO UPDATE SET
		display_name = excluded.display_name,
		endpoint_id = excluded.endpoint_id,
		harness = excluded.harness,
		protocol = excluded.protocol,
		default_model = excluded.default_model,
		default_effort = excluded.default_effort,
		default_speed = excluded.default_speed,
		args_json = excluded.args_json,
		context_policy_json = excluded.context_policy_json,
		model_context_policies_json = excluded.model_context_policies_json,
		catalog_json = excluded.catalog_json,
		harness_options_json = excluded.harness_options_json,
		share = excluded.share,
		scope_machines_json = excluded.scope_machines_json,
		delivery = excluded.delivery,
		own_service = excluded.own_service,
		updated_at = excluded.updated_at`,
		r.Name, r.DisplayName, r.EndpointID, r.Harness, r.Protocol, r.DefaultModel, r.DefaultEffort,
		r.DefaultSpeed, jsonText(r.ArgsJSON, "[]"), jsonText(r.ContextPolicyJSON, "null"),
		jsonText(r.ModelContextPoliciesJSON, "{}"), jsonText(r.CatalogJSON, "null"),
		jsonText(r.HarnessOptionsJSON, "{}"), r.Share, jsonText(r.ScopeMachinesJSON, "[]"),
		r.Delivery, r.OwnService, r.CreatedAt.UTC(), r.UpdatedAt.UTC(),
	)
	return err
}

// ListProviderEndpoints returns all stored provider endpoints ordered by creation time then ID.
func (d *Store) ListProviderEndpoints(ctx context.Context) ([]ProviderEndpointRow, error) {
	rows, err := d.Query(ctx, `SELECT `+providerEndpointCols+` FROM provider_endpoints ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ProviderEndpointRow{}
	for rows.Next() {
		r, _, err := scanProviderEndpoint(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// ProviderEndpoint reads one endpoint by ID.
func (d *Store) ProviderEndpoint(ctx context.Context, id string) (*ProviderEndpointRow, error) {
	r, ok, err := scanProviderEndpoint(d.QueryRow(ctx, `SELECT `+providerEndpointCols+` FROM provider_endpoints WHERE id = $1`, id))
	if err != nil || !ok {
		return nil, err
	}
	return &r, nil
}

// UpsertProviderEndpoint inserts or updates a single provider endpoint.
func (d *Store) UpsertProviderEndpoint(ctx context.Context, r ProviderEndpointRow) error {
	return d.Transaction(ctx, func(tx *db.Tx) error {
		return upsertProviderEndpointTx(ctx, tx, r)
	})
}

// DeleteProviderEndpoint removes an endpoint if no harness_bindings reference it.
func (d *Store) DeleteProviderEndpoint(ctx context.Context, id string) (bool, error) {
	var deleted bool
	err := d.Transaction(ctx, func(tx *db.Tx) error {
		var refs int
		if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM harness_bindings WHERE endpoint_id = $1`, id).Scan(&refs); err != nil {
			return err
		}
		if refs > 0 {
			return ErrEndpointInUse
		}
		tag, err := tx.Exec(ctx, `DELETE FROM provider_endpoints WHERE id = $1`, id)
		if err != nil {
			return err
		}
		deleted = tag.RowsAffected() > 0
		return nil
	})
	return deleted, err
}

// ListHarnessBindings returns all harness bindings ordered by creation time then name.
func (d *Store) ListHarnessBindings(ctx context.Context) ([]HarnessBindingRow, error) {
	rows, err := d.Query(ctx, `SELECT `+harnessBindingCols+` FROM harness_bindings ORDER BY created_at ASC, name ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []HarnessBindingRow{}
	for rows.Next() {
		r, _, err := scanHarnessBinding(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// HarnessBinding reads one binding by launcher name.
func (d *Store) HarnessBinding(ctx context.Context, name string) (*HarnessBindingRow, error) {
	r, ok, err := scanHarnessBinding(d.QueryRow(ctx, `SELECT `+harnessBindingCols+` FROM harness_bindings WHERE name = $1`, name))
	if err != nil || !ok {
		return nil, err
	}
	return &r, nil
}

// SaveEndpointAndBinding atomically writes an optional endpoint plus a harness binding.
func (d *Store) SaveEndpointAndBinding(ctx context.Context, ep *ProviderEndpointRow, b HarnessBindingRow) error {
	return d.Transaction(ctx, func(tx *db.Tx) error {
		if ep != nil {
			if err := upsertProviderEndpointTx(ctx, tx, *ep); err != nil {
				return err
			}
		}
		return upsertHarnessBindingTx(ctx, tx, b)
	})
}

// DeleteHarnessBinding deletes one binding by name and optionally prunes its endpoint when orphaned and requested.
func (d *Store) DeleteHarnessBinding(ctx context.Context, name string, pruneOrphanEndpoint bool) (bool, error) {
	var deleted bool
	err := d.Transaction(ctx, func(tx *db.Tx) error {
		var epID string
		err := tx.QueryRow(ctx, `SELECT endpoint_id FROM harness_bindings WHERE name = $1`, name).Scan(&epID)
		if errors.Is(err, db.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `DELETE FROM harness_bindings WHERE name = $1`, name)
		if err != nil {
			return err
		}
		deleted = tag.RowsAffected() > 0
		if deleted && pruneOrphanEndpoint && epID != "" {
			var refs int
			if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM harness_bindings WHERE endpoint_id = $1`, epID).Scan(&refs); err != nil {
				return err
			}
			if refs == 0 {
				if _, err := tx.Exec(ctx, `DELETE FROM provider_endpoints WHERE id = $1 AND standalone = 0`, epID); err != nil {
					return err
				}
			}
		}
		return nil
	})
	return deleted, err
}

// SyncProviderEndpointsAndBindings replaces the active binding set and upserts referenced endpoints atomically,
// preserving any standalone unbound endpoints and applying extra settings writes in the same transaction.
func (d *Store) SyncProviderEndpointsAndBindings(ctx context.Context, endpoints []ProviderEndpointRow, bindings []HarnessBindingRow, pruneUnusedAutoEndpoints bool, extraSettings map[string]any) error {
	return d.Transaction(ctx, func(tx *db.Tx) error {
		for _, ep := range endpoints {
			if err := upsertProviderEndpointTx(ctx, tx, ep); err != nil {
				return err
			}
		}
		keepNames := make(map[string]bool, len(bindings))
		for _, b := range bindings {
			keepNames[b.Name] = true
			if err := upsertHarnessBindingTx(ctx, tx, b); err != nil {
				return err
			}
		}
		rows, err := tx.Query(ctx, `SELECT name, endpoint_id FROM harness_bindings`)
		if err != nil {
			return err
		}
		var staleBindings []string
		var candidateEndpoints []string
		for rows.Next() {
			var name, epID string
			if err := rows.Scan(&name, &epID); err != nil {
				rows.Close()
				return err
			}
			if !keepNames[name] {
				staleBindings = append(staleBindings, name)
				candidateEndpoints = append(candidateEndpoints, epID)
			}
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if err := rows.Err(); err != nil {
			return err
		}
		for _, name := range staleBindings {
			if _, err := tx.Exec(ctx, `DELETE FROM harness_bindings WHERE name = $1`, name); err != nil {
				return err
			}
		}
		if pruneUnusedAutoEndpoints {
			keepEP := make(map[string]bool, len(endpoints))
			for _, ep := range endpoints {
				keepEP[ep.ID] = true
			}
			for _, epID := range candidateEndpoints {
				if epID == "" || keepEP[epID] {
					continue
				}
				var refs int
				if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM harness_bindings WHERE endpoint_id = $1`, epID).Scan(&refs); err != nil {
					return err
				}
				if refs == 0 {
					if _, err := tx.Exec(ctx, `DELETE FROM provider_endpoints WHERE id = $1 AND standalone = 0`, epID); err != nil {
						return err
					}
				}
			}
		}
		table := d.SettingsTable()
		for _, key := range slices.Sorted(maps.Keys(extraSettings)) {
			raw, err := json.Marshal(extraSettings[key])
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO `+table+` (key, value, updated_at) VALUES ($1, $2, persona_now())
				ON CONFLICT (key) DO UPDATE SET value = excluded.value, updated_at = persona_now()`, key, string(raw)); err != nil {
				return err
			}
		}
		return nil
	})
}

// MigrateLegacyLaunchers atomically checks the migration flag, existing normalized rows, and legacy JSON setting
// inside a single immediate write transaction so concurrent readers and writers can never race or overwrite newer saves.
func (d *Store) MigrateLegacyLaunchers(ctx context.Context, legacyKey, migratedKey string, convert func(raw json.RawMessage) ([]ProviderEndpointRow, []HarnessBindingRow, error)) error {
	return d.Transaction(ctx, func(tx *db.Tx) error {
		table := d.SettingsTable()
		var migratedRaw []byte
		err := tx.QueryRow(ctx, `SELECT value FROM `+table+` WHERE key = $1`, migratedKey).Scan(&migratedRaw)
		if err != nil && !errors.Is(err, db.ErrNoRows) {
			return err
		}
		if err == nil {
			var migrated bool
			if json.Unmarshal(migratedRaw, &migrated) == nil && migrated {
				return nil
			}
		}
		var epCount, bCount int
		if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM provider_endpoints`).Scan(&epCount); err != nil {
			return err
		}
		if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM harness_bindings`).Scan(&bCount); err != nil {
			return err
		}
		markMigrated := func() error {
			_, err := tx.Exec(ctx, `INSERT INTO `+table+` (key, value, updated_at) VALUES ($1, 'true', persona_now())
				ON CONFLICT (key) DO UPDATE SET value = 'true', updated_at = persona_now()`, migratedKey)
			return err
		}
		if epCount > 0 || bCount > 0 {
			return markMigrated()
		}
		var legacyRaw []byte
		err = tx.QueryRow(ctx, `SELECT value FROM `+table+` WHERE key = $1`, legacyKey).Scan(&legacyRaw)
		if errors.Is(err, db.ErrNoRows) {
			return markMigrated()
		}
		if err != nil {
			return err
		}
		eps, bindings, err := convert(json.RawMessage(legacyRaw))
		if err != nil {
			return err
		}
		for _, ep := range eps {
			if err := upsertProviderEndpointTx(ctx, tx, ep); err != nil {
				return err
			}
		}
		for _, b := range bindings {
			if err := upsertHarnessBindingTx(ctx, tx, b); err != nil {
				return err
			}
		}
		return markMigrated()
	})
}
