package models

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// EndpointMigrationKey records that legacy settings["launchers.managed"] has been backfilled into
// the provider_endpoints and harness_bindings SQLite tables so deleting the last binding never re-imports stale JSON.
const EndpointMigrationKey = "launchers.sqlite_migrated"

// ErrEndpointInUse wraps managerstore.ErrEndpointInUse for domain callers.
var ErrEndpointInUse = managerstore.ErrEndpointInUse

// EndpointStore is the narrow persistence interface satisfied by *managerstore.Store for Model A storage.
// In-memory test doubles that only implement Store continue to work transparently via legacy settings fallback.
type EndpointStore interface {
	ListProviderEndpoints(context.Context) ([]managerstore.ProviderEndpointRow, error)
	ProviderEndpoint(context.Context, string) (*managerstore.ProviderEndpointRow, error)
	UpsertProviderEndpoint(context.Context, managerstore.ProviderEndpointRow) error
	DeleteProviderEndpoint(context.Context, string) (bool, error)
	ListHarnessBindings(context.Context) ([]managerstore.HarnessBindingRow, error)
	HarnessBinding(context.Context, string) (*managerstore.HarnessBindingRow, error)
	SaveEndpointAndBinding(context.Context, *managerstore.ProviderEndpointRow, managerstore.HarnessBindingRow) error
	DeleteHarnessBinding(context.Context, string, bool) (bool, error)
	SyncProviderEndpointsAndBindings(context.Context, []managerstore.ProviderEndpointRow, []managerstore.HarnessBindingRow, bool, map[string]any) error
	MigrateLegacyLaunchers(context.Context, string, string, func(json.RawMessage) ([]managerstore.ProviderEndpointRow, []managerstore.HarnessBindingRow, error)) error
}

// StoredEndpoint is a reusable provider endpoint record with sealed credentials.
type StoredEndpoint struct {
	ID             string                      `json:"id"`
	DisplayName    string                      `json:"display_name,omitempty"`
	BaseURL        string                      `json:"base_url"`
	Protocol       proto.ProtocolID            `json:"protocol,omitempty"`
	ProtocolRoutes map[proto.ProtocolID]string `json:"protocol_routes,omitempty"`
	Auth           proto.AuthScheme            `json:"auth,omitempty"`
	KeySealed      string                      `json:"key_sealed,omitempty"`
	HeadersSealed  string                      `json:"headers_sealed,omitempty"`
	EnvSealed      string                      `json:"env_sealed,omitempty"`
	Proxy          string                      `json:"proxy,omitempty"`
	NoProxy        string                      `json:"no_proxy,omitempty"`
	TimeoutMS      int                         `json:"timeout_ms,omitempty"`
	Models         []proto.ProviderModel       `json:"models,omitempty"`
	Preset         string                      `json:"preset,omitempty"`
	Source         string                      `json:"source,omitempty"`
	ViaMachine     string                      `json:"via_machine,omitempty"`
	Standalone     bool                        `json:"standalone,omitempty"`
	Created        time.Time                   `json:"created"`
	Updated        time.Time                   `json:"updated"`
}

// StoredBinding binds a StoredEndpoint to a specific CLI harness or direct_api target.
type StoredBinding struct {
	Name                 string                         `json:"name"`
	DisplayName          string                         `json:"display_name,omitempty"`
	EndpointID           string                         `json:"endpoint_id"`
	Harness              string                         `json:"harness"`
	Protocol             proto.ProtocolID               `json:"protocol,omitempty"`
	DefaultModel         string                         `json:"default_model"`
	DefaultEffort        string                         `json:"default_effort,omitempty"`
	DefaultSpeed         string                         `json:"default_speed,omitempty"`
	Args                 []string                       `json:"args,omitempty"`
	ContextPolicy        *proto.ContextPolicy           `json:"context_policy,omitempty"`
	ModelContextPolicies map[string]proto.ContextPolicy `json:"model_context_policies,omitempty"`
	Catalog              *proto.CatalogSpec             `json:"catalog,omitempty"`
	HarnessOptions       map[string]any                 `json:"harness_options,omitempty"`
	Share                string                         `json:"share,omitempty"`
	ScopeMachines        []string                       `json:"scope_machines,omitempty"`
	Delivery             string                         `json:"delivery,omitempty"`
	OwnService           string                         `json:"own_service,omitempty"`
	Created              time.Time                      `json:"created"`
	Updated              time.Time                      `json:"updated"`
}

// BaseURLFor returns the endpoint's BaseURL for protocol p, checking ProtocolRoutes before falling back to BaseURL.
func (e StoredEndpoint) BaseURLFor(p proto.ProtocolID) string {
	norm := proto.NormalizeProtocolID(string(p))
	if norm != "" && e.ProtocolRoutes != nil {
		if route := strings.TrimSpace(e.ProtocolRoutes[norm]); route != "" {
			return route
		}
	}
	return e.BaseURL
}

// Spec projects StoredEndpoint to a secret-free wire EndpointSpec.
func (e StoredEndpoint) Spec(headerNames, bindings []string) proto.EndpointSpec {
	return proto.EndpointSpec{
		ID:             e.ID,
		DisplayName:    e.DisplayName,
		BaseURL:        e.BaseURL,
		Protocol:       e.Protocol,
		ProtocolRoutes: maps.Clone(e.ProtocolRoutes),
		Auth:           e.Auth,
		HasKey:         e.KeySealed != "",
		HasHeaders:     e.HeadersSealed != "",
		HeaderNames:    slices.Clone(headerNames),
		HasEnv:         e.EnvSealed != "",
		Proxy:          e.Proxy,
		NoProxy:        e.NoProxy,
		TimeoutMS:      e.TimeoutMS,
		Models:         slices.Clone(e.Models),
		Preset:         e.Preset,
		Source:         e.Source,
		ViaMachine:     e.ViaMachine,
		Bindings:       slices.Clone(bindings),
	}
}

// DefaultEndpointID returns the deterministic endpoint ID derived from a legacy launcher name.
func DefaultEndpointID(launcherName string) string { return "ep_" + launcherName }

func storedEndpointToRow(e StoredEndpoint) managerstore.ProviderEndpointRow {
	routes, _ := json.Marshal(e.ProtocolRoutes)
	if len(e.ProtocolRoutes) == 0 {
		routes = json.RawMessage("{}")
	}
	models, _ := json.Marshal(e.Models)
	if len(e.Models) == 0 {
		models = json.RawMessage("[]")
	}
	return managerstore.ProviderEndpointRow{
		ID:             e.ID,
		DisplayName:    e.DisplayName,
		BaseURL:        e.BaseURL,
		Protocol:       string(e.Protocol),
		ProtocolRoutes: routes,
		Auth:           string(e.Auth),
		KeySealed:      e.KeySealed,
		HeadersSealed:  e.HeadersSealed,
		EnvSealed:      e.EnvSealed,
		Proxy:          e.Proxy,
		NoProxy:        e.NoProxy,
		TimeoutMS:      e.TimeoutMS,
		ModelsJSON:     models,
		Preset:         e.Preset,
		Source:         e.Source,
		ViaMachine:     e.ViaMachine,
		Standalone:     e.Standalone,
		CreatedAt:      e.Created,
		UpdatedAt:      e.Updated,
	}
}

func storedEndpointFromRow(r managerstore.ProviderEndpointRow) StoredEndpoint {
	e := StoredEndpoint{
		ID:            r.ID,
		DisplayName:   r.DisplayName,
		BaseURL:       r.BaseURL,
		Protocol:      proto.NormalizeProtocolID(r.Protocol),
		Auth:          proto.AuthScheme(r.Auth),
		KeySealed:     r.KeySealed,
		HeadersSealed: r.HeadersSealed,
		EnvSealed:     r.EnvSealed,
		Proxy:         r.Proxy,
		NoProxy:       r.NoProxy,
		TimeoutMS:     r.TimeoutMS,
		Preset:        r.Preset,
		Source:        r.Source,
		ViaMachine:    r.ViaMachine,
		Standalone:    r.Standalone,
		Created:       r.CreatedAt,
		Updated:       r.UpdatedAt,
	}
	if len(r.ProtocolRoutes) > 0 && string(r.ProtocolRoutes) != "{}" {
		_ = json.Unmarshal(r.ProtocolRoutes, &e.ProtocolRoutes)
	}
	if len(r.ModelsJSON) > 0 && string(r.ModelsJSON) != "[]" {
		_ = json.Unmarshal(r.ModelsJSON, &e.Models)
	}
	return e
}

func storedBindingToRow(b StoredBinding) managerstore.HarnessBindingRow {
	args, _ := json.Marshal(b.Args)
	if len(b.Args) == 0 {
		args = json.RawMessage("[]")
	}
	cp := json.RawMessage("null")
	if b.ContextPolicy != nil {
		cp, _ = json.Marshal(b.ContextPolicy)
	}
	mcp := json.RawMessage("{}")
	if len(b.ModelContextPolicies) > 0 {
		mcp, _ = json.Marshal(b.ModelContextPolicies)
	}
	cat := json.RawMessage("null")
	if b.Catalog != nil {
		cat, _ = json.Marshal(b.Catalog)
	}
	opts := json.RawMessage("{}")
	if len(b.HarnessOptions) > 0 {
		opts, _ = json.Marshal(b.HarnessOptions)
	}
	scope, _ := json.Marshal(b.ScopeMachines)
	if len(b.ScopeMachines) == 0 {
		scope = json.RawMessage("[]")
	}
	return managerstore.HarnessBindingRow{
		Name:                     b.Name,
		DisplayName:              b.DisplayName,
		EndpointID:               b.EndpointID,
		Harness:                  b.Harness,
		Protocol:                 string(b.Protocol),
		DefaultModel:             b.DefaultModel,
		DefaultEffort:            b.DefaultEffort,
		DefaultSpeed:             b.DefaultSpeed,
		ArgsJSON:                 args,
		ContextPolicyJSON:        cp,
		ModelContextPoliciesJSON: mcp,
		CatalogJSON:              cat,
		HarnessOptionsJSON:       opts,
		Share:                    b.Share,
		ScopeMachinesJSON:        scope,
		Delivery:                 b.Delivery,
		OwnService:               b.OwnService,
		CreatedAt:                b.Created,
		UpdatedAt:                b.Updated,
	}
}

func storedBindingFromRow(r managerstore.HarnessBindingRow) StoredBinding {
	b := StoredBinding{
		Name:          r.Name,
		DisplayName:   r.DisplayName,
		EndpointID:    r.EndpointID,
		Harness:       r.Harness,
		Protocol:      proto.NormalizeProtocolID(r.Protocol),
		DefaultModel:  r.DefaultModel,
		DefaultEffort: r.DefaultEffort,
		DefaultSpeed:  r.DefaultSpeed,
		Share:         r.Share,
		Delivery:      r.Delivery,
		OwnService:    r.OwnService,
		Created:       r.CreatedAt,
		Updated:       r.UpdatedAt,
	}
	if len(r.ArgsJSON) > 0 && string(r.ArgsJSON) != "[]" {
		_ = json.Unmarshal(r.ArgsJSON, &b.Args)
	}
	if len(r.ContextPolicyJSON) > 0 && string(r.ContextPolicyJSON) != "null" {
		var cp proto.ContextPolicy
		if json.Unmarshal(r.ContextPolicyJSON, &cp) == nil {
			b.ContextPolicy = &cp
		}
	}
	if len(r.ModelContextPoliciesJSON) > 0 && string(r.ModelContextPoliciesJSON) != "{}" {
		_ = json.Unmarshal(r.ModelContextPoliciesJSON, &b.ModelContextPolicies)
	}
	if len(r.CatalogJSON) > 0 && string(r.CatalogJSON) != "null" {
		var cat proto.CatalogSpec
		if json.Unmarshal(r.CatalogJSON, &cat) == nil {
			b.Catalog = &cat
		}
	}
	if len(r.HarnessOptionsJSON) > 0 && string(r.HarnessOptionsJSON) != "{}" {
		_ = json.Unmarshal(r.HarnessOptionsJSON, &b.HarnessOptions)
	}
	if len(r.ScopeMachinesJSON) > 0 && string(r.ScopeMachinesJSON) != "[]" {
		_ = json.Unmarshal(r.ScopeMachinesJSON, &b.ScopeMachines)
	}
	return b
}

// SplitStoredLauncher decomposes a legacy or materialized StoredLauncher into its normalized
// StoredEndpoint and StoredBinding pair with zero data loss.
func SplitStoredLauncher(l StoredLauncher) (StoredEndpoint, StoredBinding) {
	epID := cmp.Or(strings.TrimSpace(l.EndpointID), DefaultEndpointID(l.Name))
	desc, ok := harnesspolicy.ResolveHarness(l.Kind, l.Agent)
	harnessID := desc.ID
	if !ok {
		if l.Kind == "api" {
			harnessID = harnesspolicy.DirectAPIHarnessID
		} else {
			harnessID = l.AgentType()
		}
	}
	protocol := proto.NormalizeProtocolID(l.API)
	if protocol == "" || (harnessID != harnesspolicy.DirectAPIHarnessID && !harnesspolicy.SupportsProtocol(harnessID, protocol)) {
		protocol = harnesspolicy.DefaultProtocolOf(harnessID, l.BaseURL)
	}
	opts := maps.Clone(l.HarnessOptions)
	for _, k := range claudeLegacyOptionKeys {
		delete(opts, k)
	}
	setStr := func(k, v string) {
		if v != "" {
			if opts == nil {
				opts = map[string]any{}
			}
			opts[k] = v
		}
	}
	setBool := func(k string, v bool) {
		if v {
			if opts == nil {
				opts = map[string]any{}
			}
			opts[k] = true
		}
	}
	setInt := func(k string, v int) {
		if v != 0 {
			if opts == nil {
				opts = map[string]any{}
			}
			opts[k] = v
		}
	}
	setStr("opus_model", l.OpusModel)
	setStr("sonnet_model", l.SonnetModel)
	setStr("haiku_model", l.HaikuModel)
	setStr("fable_model", l.FableModel)
	setStr("small_model", l.SmallModel)
	setStr("subagent_model", l.SubagentModel)
	setBool("subagent_force", l.SubagentForce)
	setBool("catalog_only", l.CatalogOnly)
	setStr("custom_model", l.CustomModel)
	setStr("custom_model_name", l.CustomModelName)
	setStr("custom_model_description", l.CustomModelDescription)
	setInt("compact_window", l.CompactWindow)
	setInt("max_context", l.MaxContext)
	if len(opts) == 0 {
		opts = nil
	}

	ep := StoredEndpoint{
		ID:            epID,
		DisplayName:   l.DisplayName,
		BaseURL:       l.BaseURL,
		Protocol:      protocol,
		Auth:          proto.AuthScheme(l.Auth),
		KeySealed:     l.KeySealed,
		HeadersSealed: l.HeadersSealed,
		EnvSealed:     l.EnvSealed,
		Proxy:         l.Proxy,
		NoProxy:       l.NoProxy,
		TimeoutMS:     l.TimeoutMS,
		Models:        slices.Clone(l.Models),
		Preset:        l.Preset,
		Source:        l.Source,
		ViaMachine:    l.ViaMachine,
		Created:       l.Created,
		Updated:       l.Updated,
	}
	b := StoredBinding{
		Name:                 l.Name,
		DisplayName:          l.DisplayName,
		EndpointID:           epID,
		Harness:              harnessID,
		Protocol:             protocol,
		DefaultModel:         l.Model,
		DefaultEffort:        l.Effort,
		DefaultSpeed:         l.Speed,
		Args:                 slices.Clone(l.Args),
		ContextPolicy:        l.ContextPolicy,
		ModelContextPolicies: maps.Clone(l.ModelContextPolicies),
		Catalog:              l.Catalog,
		HarnessOptions:       opts,
		Share:                l.Share,
		ScopeMachines:        slices.Clone(l.ScopeMachines),
		Delivery:             l.Delivery,
		OwnService:           l.OwnService,
		Created:              l.Created,
		Updated:              l.Updated,
	}
	return ep, b
}

// CompileStoredLauncher deterministically projects a normalized (StoredEndpoint, StoredBinding) pair into
// the legacy StoredLauncher / proto.ManagedLauncher shape so existing sync, pickers, schedules, and older
// personad-node builds remain 100% compatible.
func CompileStoredLauncher(ep StoredEndpoint, b StoredBinding) StoredLauncher {
	protocol := cmp.Or(b.Protocol, ep.Protocol, harnesspolicy.DefaultProtocolOf(b.Harness, ep.BaseURL))
	kind, agent := "launcher", b.Harness
	if b.Harness == harnesspolicy.DirectAPIHarnessID {
		kind, agent = "api", ""
	} else if u, ok := harnesspolicy.UnnamedEngine(); ok && b.Harness == u.ID {
		agent = ""
	}
	api := proto.LegacyAPIString(protocol)
	// Preserve historic wire shape: Claude launchers store "" or "messages"; direct API stores legacy API token.
	optStr := func(k string) string {
		if b.HarnessOptions == nil {
			return ""
		}
		v, _ := b.HarnessOptions[k].(string)
		return v
	}
	optBool := func(k string) bool {
		if b.HarnessOptions == nil {
			return false
		}
		v, _ := b.HarnessOptions[k].(bool)
		return v
	}
	optInt := func(k string) int {
		if b.HarnessOptions == nil {
			return 0
		}
		switch n := b.HarnessOptions[k].(type) {
		case int:
			return n
		case float64:
			return int(n)
		}
		return 0
	}
	updated := b.Updated
	if ep.Updated.After(updated) {
		updated = ep.Updated
	}
	created := b.Created
	if created.IsZero() {
		created = ep.Created
	}
	return StoredLauncher{
		ManagedLauncher: proto.ManagedLauncher{
			EndpointID:             ep.ID,
			HarnessOptions:         maps.Clone(b.HarnessOptions),
			ContextPolicy:          b.ContextPolicy,
			ModelContextPolicies:   maps.Clone(b.ModelContextPolicies),
			Catalog:                b.Catalog,
			Kind:                   kind,
			Agent:                  agent,
			API:                    api,
			Name:                   b.Name,
			BaseURL:                ep.BaseURLFor(protocol),
			Model:                  b.DefaultModel,
			SmallModel:             optStr("small_model"),
			SubagentModel:          optStr("subagent_model"),
			SubagentForce:          optBool("subagent_force"),
			CustomModel:            optStr("custom_model"),
			CustomModelName:        optStr("custom_model_name"),
			CustomModelDescription: optStr("custom_model_description"),
			Args:                   slices.Clone(b.Args),
			Auth:                   string(ep.Auth),
			CatalogOnly:            optBool("catalog_only"),
			Models:                 slices.Clone(ep.Models),
			OpusModel:              optStr("opus_model"),
			SonnetModel:            optStr("sonnet_model"),
			HaikuModel:             optStr("haiku_model"),
			FableModel:             optStr("fable_model"),
			Proxy:                  ep.Proxy,
			NoProxy:                ep.NoProxy,
			TimeoutMS:              ep.TimeoutMS,
			CompactWindow:          optInt("compact_window"),
			MaxContext:             optInt("max_context"),
			Effort:                 b.DefaultEffort,
			Source:                 ep.Source,
			Delivery:               b.Delivery,
			OwnService:             b.OwnService,
		},
		Speed:         b.DefaultSpeed,
		KeySealed:     ep.KeySealed,
		HeadersSealed: ep.HeadersSealed,
		EnvSealed:     ep.EnvSealed,
		Preset:        ep.Preset,
		DisplayName:   cmp.Or(b.DisplayName, ep.DisplayName),
		Share:         b.Share,
		ScopeMachines: slices.Clone(b.ScopeMachines),
		ViaMachine:    ep.ViaMachine,
		Created:       created,
		Updated:       updated,
	}
}

// CompileLaunchBundle projects a normalized (StoredEndpoint, StoredBinding) plus opened credentials into
// a proto.LaunchBundle ready for node/launcherbind consumption.
func CompileLaunchBundle(ep StoredEndpoint, b StoredBinding, apiKey, headers, env, rev string) proto.LaunchBundle {
	protocol := cmp.Or(b.Protocol, ep.Protocol, harnesspolicy.DefaultProtocolOf(b.Harness, ep.BaseURL))
	return proto.LaunchBundle{
		BindingID:            b.Name,
		EndpointID:           ep.ID,
		Rev:                  rev,
		Harness:              b.Harness,
		Protocol:             protocol,
		BaseURL:              proto.APIBaseURL(ep.BaseURLFor(protocol), string(protocol)),
		Auth:                 ep.Auth,
		APIKey:               apiKey,
		Headers:              headers,
		Env:                  env,
		Proxy:                ep.Proxy,
		NoProxy:              ep.NoProxy,
		TimeoutMS:            ep.TimeoutMS,
		DefaultModel:         b.DefaultModel,
		DefaultEffort:        b.DefaultEffort,
		DefaultSpeed:         b.DefaultSpeed,
		Models:               slices.Clone(ep.Models),
		Args:                 slices.Clone(b.Args),
		HarnessOptions:       maps.Clone(b.HarnessOptions),
		ContextPolicy:        b.ContextPolicy,
		ModelContextPolicies: maps.Clone(b.ModelContextPolicies),
		Catalog:              b.Catalog,
		Delivery:             b.Delivery,
		OwnService:           b.OwnService,
	}
}

func (d *Domain) endpointStore() EndpointStore {
	st := d.store()
	if st == nil {
		return nil
	}
	es, _ := st.(EndpointStore)
	return es
}

// ensureMigrated performs an idempotent, transactionally atomic one-time backfill from legacy
// settings["launchers.managed"] into the provider_endpoints and harness_bindings SQLite tables.
// Steady-state reads short-circuit on the read pool via st.Setting without acquiring the SQLite writer lock.
func (d *Domain) ensureMigrated(ctx context.Context, st Store, es EndpointStore) error {
	if st != nil {
		var migrated bool
		if ok, err := st.Setting(ctx, EndpointMigrationKey, &migrated); err == nil && ok && migrated {
			return nil
		}
	}
	return es.MigrateLegacyLaunchers(ctx, ManagedLaunchersKey, EndpointMigrationKey, func(raw json.RawMessage) ([]managerstore.ProviderEndpointRow, []managerstore.HarnessBindingRow, error) {
		var legacy []StoredLauncher
		if err := json.Unmarshal(raw, &legacy); err != nil {
			return nil, nil, err
		}
		eps := make([]managerstore.ProviderEndpointRow, 0, len(legacy))
		bindings := make([]managerstore.HarnessBindingRow, 0, len(legacy))
		seenEP := map[string]bool{}
		for _, l := range legacy {
			ep, b := SplitStoredLauncher(l)
			if !seenEP[ep.ID] {
				seenEP[ep.ID] = true
				eps = append(eps, storedEndpointToRow(ep))
			}
			bindings = append(bindings, storedBindingToRow(b))
		}
		return eps, bindings, nil
	})
}

// ReadEndpoints returns every reusable StoredEndpoint and a map of endpoint ID -> bound launcher names.
func (d *Domain) ReadEndpoints(ctx context.Context) ([]StoredEndpoint, map[string][]string, error) {
	st := d.store()
	if st == nil {
		return nil, nil, i18n.Err("assistant-models.err_no_database")
	}
	if es := d.endpointStore(); es != nil {
		if err := d.ensureMigrated(ctx, st, es); err != nil {
			return nil, nil, err
		}
		epRows, err := es.ListProviderEndpoints(ctx)
		if err != nil {
			return nil, nil, err
		}
		bRows, err := es.ListHarnessBindings(ctx)
		if err != nil {
			return nil, nil, err
		}
		eps := make([]StoredEndpoint, 0, len(epRows))
		for _, r := range epRows {
			eps = append(eps, storedEndpointFromRow(r))
		}
		byEP := make(map[string][]string, len(eps))
		for _, b := range bRows {
			byEP[b.EndpointID] = append(byEP[b.EndpointID], b.Name)
		}
		return eps, byEP, nil
	}
	// Fallback for in-memory test stores without SQLite tables: project endpoints from stored launchers.
	list, err := d.ReadStoredLaunchers(ctx)
	if err != nil {
		return nil, nil, err
	}
	var eps []StoredEndpoint
	seen := map[string]bool{}
	byEP := map[string][]string{}
	for _, l := range list {
		ep, b := SplitStoredLauncher(l)
		if !seen[ep.ID] {
			seen[ep.ID] = true
			eps = append(eps, ep)
		}
		byEP[ep.ID] = append(byEP[ep.ID], b.Name)
	}
	return eps, byEP, nil
}

// ReadEndpoint reads a single StoredEndpoint by ID (nil, nil when not found).
func (d *Domain) ReadEndpoint(ctx context.Context, id string) (*StoredEndpoint, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, nil
	}
	st := d.store()
	if st == nil {
		return nil, i18n.Err("assistant-models.err_no_database")
	}
	if es := d.endpointStore(); es != nil {
		if err := d.ensureMigrated(ctx, st, es); err != nil {
			return nil, err
		}
		row, err := es.ProviderEndpoint(ctx, id)
		if err != nil || row == nil {
			return nil, err
		}
		ep := storedEndpointFromRow(*row)
		return &ep, nil
	}
	eps, _, err := d.ReadEndpoints(ctx)
	if err != nil {
		return nil, err
	}
	for _, ep := range eps {
		if ep.ID == id {
			ep := ep
			return &ep, nil
		}
	}
	return nil, nil
}

// SaveEndpoint persists a reusable StoredEndpoint directly to SQLite.
func (d *Domain) SaveEndpoint(ctx context.Context, ep StoredEndpoint) error {
	st := d.store()
	if st == nil {
		return i18n.Err("assistant-models.err_no_database")
	}
	es := d.endpointStore()
	if es == nil {
		return errors.New("endpoint store unavailable")
	}
	if err := d.ensureMigrated(ctx, st, es); err != nil {
		return err
	}
	return es.UpsertProviderEndpoint(ctx, storedEndpointToRow(ep))
}

// DeleteEndpoint deletes a standalone StoredEndpoint (fails with ErrEndpointInUse if any binding references it).
func (d *Domain) DeleteEndpoint(ctx context.Context, id string) (bool, error) {
	st := d.store()
	if st == nil {
		return false, i18n.Err("assistant-models.err_no_database")
	}
	es := d.endpointStore()
	if es == nil {
		return false, errors.New("endpoint store unavailable")
	}
	if err := d.ensureMigrated(ctx, st, es); err != nil {
		return false, err
	}
	return es.DeleteProviderEndpoint(ctx, id)
}
