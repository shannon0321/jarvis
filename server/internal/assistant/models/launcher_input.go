package models

import (
	"cmp"
	"encoding/json"
	"maps"
	"net/url"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/approval"
	"github.com/shannon0321/jarvis/server/internal/assistant/models/importenv"
	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/modelproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type LauncherInput struct {
	ContextPolicy        *proto.ContextPolicy                     `json:"context_policy"`
	ModelContextPolicies *map[string]proto.ContextPolicy          `json:"model_context_policies"`
	ContextModels        *map[string]proto.ModelContextCapability `json:"context_models"`

	// Model A additive fields: EndpointID reuses an existing ProviderEndpoint; Harness and Protocol are the
	// canonical brand-agnostic equivalents of (Kind, Agent) and API; HarnessOptions carries typed harness options.
	EndpointID     string         `json:"endpoint_id,omitempty"`
	Harness        string         `json:"harness,omitempty"`
	Protocol       string         `json:"protocol,omitempty"`
	HarnessOptions map[string]any `json:"harness_options,omitempty"`

	ExpectedRevision       string   `json:"-"`
	Kind                   string   `json:"kind"`
	Agent                  string   `json:"agent"`
	API                    string   `json:"api"`
	Name                   string   `json:"name"`
	BaseURL                string   `json:"base_url"`
	Model                  string   `json:"model"`
	SmallModel             string   `json:"small_model"`
	SubagentModel          string   `json:"subagent_model"`
	CustomModel            string   `json:"custom_model"`
	CustomModelName        string   `json:"custom_model_name"`
	CustomModelDescription string   `json:"custom_model_description"`
	Args                   []string `json:"args"`
	APIKey                 *string  `json:"api_key"` // nil or "" on an update keeps the key
	// APIKeyReference is a reference to a provider extension's secret in place of the key (launcher_secrets.go); nil
	// or "" keeps the key, and a key given later replaces it.
	APIKeyReference *string `json:"api_key_reference"`
	Auth            string  `json:"auth"` // api_key (x-api-key, the default) or bearer (Authorization: Bearer)
	// Preset is the provider it is added from (GET /api/v1/launchers/presets): what is left empty is filled in, the
	// name too (POST only).
	Preset string `json:"preset,omitempty"`
	// DisplayName is the name shown, any language; nil on an update keeps it; empty on a provider the hub names from a preset is the preset's name.
	DisplayName *string `json:"display_name"`
	// Assign (POST only): the categories (assistant, agent.new) to put on the new provider, each only while it is
	// still at its default.
	Assign []string `json:"assign,omitempty"`

	// #2455's fields (proto.ManagedLauncher). Each is a pointer: left out (an app from before them) keeps what is
	// stored on an update. Headers "" clears them; like the key they are sealed and never sent back.
	Models        *[]proto.ProviderModel `json:"models"`
	OpusModel     *string                `json:"opus_model"`
	SonnetModel   *string                `json:"sonnet_model"`
	HaikuModel    *string                `json:"haiku_model"`
	FableModel    *string                `json:"fable_model"`
	CatalogOnly   *bool                  `json:"catalog_only"`
	SubagentForce *bool                  `json:"subagent_force"`
	Headers       *string                `json:"headers"`
	Env           *string                `json:"env"` // one NAME=value a line (#5953); "" clears it; sealed like Headers
	Proxy         *string                `json:"proxy"`
	NoProxy       *string                `json:"no_proxy"`
	TimeoutMS     *int                   `json:"timeout_ms"`
	CompactWindow *int                   `json:"compact_window"`
	MaxContext    *int                   `json:"max_context"`
	Speed         *string                `json:"speed"`
	Effort        *string                `json:"effort"`
	// ViaMachine (kind api): the computer that sends its requests (models_via.go); nil keeps it, "" this manager.
	ViaMachine *string `json:"via_machine"`

	// The device scope (models_launchers_scope.go); left out keeps what is stored.
	ScopeInput

	// KeyRefSealed and MachineRefsSealed are the references above, checked and sealed (sealKeyReferences).
	KeyRefSealed      string            `json:"-"`
	MachineRefsSealed map[string]string `json:"-"`
	// BaseEndpoint carries the resolved StoredEndpoint when EndpointID reuses an existing reusable endpoint.
	BaseEndpoint *StoredEndpoint `json:"-"`
	// modelsNamed: for each of Models, whether the body named any of reportedKeys for it (false or null too), as the
	// web does and older apps never do (keepReported).
	modelsNamed []bool
}

// UnmarshalJSON decodes the body as usual and notes which models name a field of a gateway's report (modelsNamed).
func (in *LauncherInput) UnmarshalJSON(b []byte) error {
	type plain LauncherInput
	if err := json.Unmarshal(b, (*plain)(in)); err != nil {
		return err
	}
	var raw struct {
		Models []map[string]json.RawMessage `json:"models"`
	}
	in.modelsNamed = nil
	if json.Unmarshal(b, &raw) == nil {
		for _, m := range raw.Models {
			in.modelsNamed = append(in.modelsNamed, namesReportedMetadata(m))
		}
	}
	return nil
}

// checkEffort: a thinking level that the provider's CLI declares (Claude Code's: CLAUDE_CODE_EFFORT_LEVEL), or none. whose
// is the error's key (err_effort_<whose>: default, model, model_default), model the model it names.
func (in LauncherInput) checkEffort(whose, model, e string) error {
	cli, _ := harnesspolicy.EngineOf(cmp.Or(in.Agent, "claude"))
	if modelcatalog.Accepts(cmp.Or(cli.ID, "claude"), nil, e) {
		return nil
	}
	return i18n.Err("assistant-models_launchers.err_effort_"+whose, i18n.Args{"model": model, "effort": strconv.Quote(e), "levels": strings.Join(cli.EffortLevels(), " / ")})
}

// CheckEnv: one NAME=value a line ("export " before it is fine), NAME a shell variable's name; a line starting with #
// is a comment. The rules of the node's envLine (node/launcherenv.go) and the web's envProblem. The error never quotes
// a line: a value may be a secret.
func CheckEnv(raw string) error {
	lines := 0
	for i, line := range strings.Split(raw, "\n") {
		line = strings.TrimFunc(line, func(r rune) bool { return unicode.IsSpace(r) || r == '\uFEFF' })
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		lines++
		name, _, ok := strings.Cut(exportPrefix.ReplaceAllString(line, ""), "=")
		if !ok || !importenv.Name.MatchString(strings.TrimSpace(name)) || strings.ContainsRune(line, 0) {
			return i18n.Err("assistant-models_launchers.err_env_line", i18n.Args{"line": i + 1})
		}
		if lines > importenv.Limit {
			return i18n.Err("assistant-models_launchers.err_env_limit")
		}
	}
	return nil
}

var exportPrefix = lazyre.New(`^export\s+`)

func (in LauncherInput) CheckProvider() error {
	if err := contextpolicy.ValidateValues(in.ContextPolicy); err != nil {
		return err
	}
	if in.ModelContextPolicies != nil {
		for model, policy := range *in.ModelContextPolicies {
			if !proto.ValidModelID(model) {
				return contextpolicy.Refuse(contextpolicy.OutOfRange)
			}
			if err := contextpolicy.ValidateValues(&policy); err != nil {
				return err
			}
		}
	}
	if in.ContextModels != nil {
		for model, capability := range *in.ContextModels {
			if !proto.ValidModelID(model) {
				return contextpolicy.Refuse(contextpolicy.OutOfRange)
			}
			if err := contextpolicy.ValidateCapability(capability); err != nil {
				return err
			}
		}
	}

	if in.Models != nil {
		seen := map[string]bool{}
		for _, m := range *in.Models {
			id := strings.TrimSpace(m.ID)
			if id == "" {
				return i18n.Err("assistant-models_launchers.err_model_no_id")
			}
			if seen[id] {
				return i18n.Err("assistant-models_launchers.err_model_duplicate", i18n.Args{"model": id})
			}
			seen[id] = true
			if m.ContextWindow < 0 {
				return i18n.Err("assistant-models_launchers.err_model_context_negative", i18n.Args{"model": id})
			}
			if m.MaxOutputTokens < 0 {
				return i18n.Err("assistant-models_launchers.err_model_output_negative", i18n.Args{"model": id})
			}
			for _, e := range m.Efforts {
				if e == "" {
					return i18n.Err("assistant-models_launchers.err_model_effort_empty", i18n.Args{"model": id})
				}
				if err := in.checkEffort("model", id, e); err != nil {
					return err
				}
			}
			if err := in.checkEffort("model_default", id, m.DefaultEffort); err != nil {
				return err
			}
			if m.DefaultEffort != "" && len(m.Efforts) > 0 && !slices.Contains(m.Efforts, m.DefaultEffort) {
				return i18n.Err("assistant-models_launchers.err_model_default_effort_unlisted", i18n.Args{"model": id})
			}
		}
	}
	if in.Speed != nil && *in.Speed != "" {
		engine, _ := harnesspolicy.EngineOf(in.Agent)
		if in.Kind == "api" || !slices.Contains(engine.StartSpeeds, *in.Speed) {
			return i18n.Err("assistant-models.err_speed")
		}
	}
	if in.Effort != nil {
		if err := in.checkEffort("default", "", *in.Effort); err != nil {
			return err
		}
	}
	for _, v := range []struct {
		key   string
		value *int
	}{{"err_timeout_negative", in.TimeoutMS}, {"err_compact_window_negative", in.CompactWindow}, {"err_max_context_negative", in.MaxContext}} {
		if v.value != nil && *v.value < 0 {
			return i18n.Err("assistant-models_launchers." + v.key)
		}
	}
	if in.Proxy != nil && strings.TrimSpace(*in.Proxy) != "" {
		u, err := url.Parse(strings.TrimSpace(*in.Proxy))
		if err != nil || u.Host == "" || !slices.Contains([]string{"http", "https", "socks5", "socks5h"}, u.Scheme) {
			return i18n.Err("assistant-models_launchers.err_proxy")
		}
		// The proxy is stored and shown as is (not sealed): a password in it would go back to every client.
		if u.User != nil {
			return i18n.Err("assistant-models_launchers.err_proxy_credentials")
		}
	}
	if in.Headers != nil {
		if err := CheckHeaders(*in.Headers); err != nil {
			return err
		}
	}
	if in.Env != nil {
		if err := CheckEnv(*in.Env); err != nil {
			return err
		}
	}
	for _, v := range []*string{in.OpusModel, in.SonnetModel, in.HaikuModel, in.FableModel} {
		if v != nil && len(strings.TrimSpace(*v)) > 200 {
			return i18n.Err("assistant-models_launchers.err_tier_model_long")
		}
	}
	return nil
}

// applyProvider writes the #2455 fields given into s (headers apart: they are sealed by the caller).
func (in LauncherInput) applyProvider(s *StoredLauncher) {
	if in.ContextPolicy != nil {
		s.ContextPolicy = in.ContextPolicy
		if contextpolicy.Empty(s.ContextPolicy) {
			s.ContextPolicy = nil
		}
	}
	if in.ModelContextPolicies != nil {
		s.ModelContextPolicies = *in.ModelContextPolicies
	}
	if in.ContextModels != nil {
		var catalog proto.CatalogSpec
		if s.Catalog != nil {
			catalog = *s.Catalog
		}
		catalog.ContextModels = *in.ContextModels
		s.Catalog = &catalog
	}

	str := func(dst *string, v *string) {
		if v != nil {
			*dst = strings.TrimSpace(*v)
		}
	}
	num := func(dst *int, v *int) {
		if v != nil {
			*dst = *v
		}
	}
	if in.Models != nil {
		var rows []proto.ProviderModel
		for i, m := range *in.Models {
			m.ID, m.Name = strings.TrimSpace(m.ID), strings.TrimSpace(m.Name)
			rows = append(rows, keepReported(m, s.Models, i < len(in.modelsNamed) && in.modelsNamed[i]))
		}
		s.Models = rows
	}
	str(&s.OpusModel, in.OpusModel)
	str(&s.SonnetModel, in.SonnetModel)
	str(&s.HaikuModel, in.HaikuModel)
	str(&s.FableModel, in.FableModel)
	str(&s.Proxy, in.Proxy)
	str(&s.NoProxy, in.NoProxy)
	str(&s.Effort, in.Effort)
	str(&s.Speed, in.Speed)
	num(&s.TimeoutMS, in.TimeoutMS)
	num(&s.CompactWindow, in.CompactWindow)
	num(&s.MaxContext, in.MaxContext)
	if in.CatalogOnly != nil {
		s.CatalogOnly = *in.CatalogOnly
	}
	if in.SubagentForce != nil {
		s.SubagentForce = *in.SubagentForce
	}
	// thinking levels in the words this provider's agent or API takes, kept with the models or not: the kind or agent
	// may have changed
	vocab := providerEffortVocab(s.Kind, s.AgentType())
	s.Models = slices.Clone(s.Models) // an update's are the stored record's until now
	for i := range s.Models {
		s.Models[i] = settleSavedEfforts(s.Models[i], vocab)
	}
}

// MaxDisplayName is how long a provider's display name may be, in characters (err_display_name).
const MaxDisplayName = 64

// GatewayHost is the host of a provider's Base URL, lower case; "" without one.
func GatewayHost(baseURL string) string {
	u, err := url.Parse(baseURL)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

// onlyHost says whether a bypass list names host and nothing else, as iOS reads No Proxy back.
func onlyHost(list, host string) bool {
	hosts := strings.FieldsFunc(strings.ToLower(list), func(r rune) bool { return r == ',' || unicode.IsSpace(r) })
	return host != "" && len(hosts) == 1 && hosts[0] == host
}

// claudeLegacyOptionKeys enumerates the 13 Claude harness options that mirror legacy top-level fields on
// StoredLauncher. Keeping them strictly synchronized prevents cleared values from resurrecting on SQLite reload.
var claudeLegacyOptionKeys = []string{
	"opus_model", "sonnet_model", "haiku_model", "fable_model",
	"small_model", "subagent_model", "subagent_force", "catalog_only",
	"custom_model", "custom_model_name", "custom_model_description",
	"compact_window", "max_context",
}

func harnessOptString(opts map[string]any, key string) (string, bool) {
	if opts == nil {
		return "", false
	}
	raw, ok := opts[key]
	if !ok {
		return "", false
	}
	s, ok := raw.(string)
	return s, ok
}

func harnessOptBool(opts map[string]any, key string) (bool, bool) {
	if opts == nil {
		return false, false
	}
	raw, ok := opts[key]
	if !ok {
		return false, false
	}
	b, ok := raw.(bool)
	return b, ok
}

func harnessOptInt(opts map[string]any, key string) (int, bool) {
	if opts == nil {
		return 0, false
	}
	raw, ok := opts[key]
	if !ok {
		return 0, false
	}
	switch n := raw.(type) {
	case int:
		return n, true
	case float64:
		if n == float64(int(n)) {
			return int(n), true
		}
	}
	return 0, false
}

// applyClaudeHarnessOptionsToInput synchronizes legacy Claude option keys supplied in in.HarnessOptions into the
// corresponding top-level LauncherInput fields when the top-level field was not explicitly supplied.
func applyClaudeHarnessOptionsToInput(in *LauncherInput, old *StoredLauncher) {
	if len(in.HarnessOptions) == 0 {
		return
	}
	setPtrStr := func(dst **string, key string) {
		if *dst == nil {
			if s, ok := harnessOptString(in.HarnessOptions, key); ok {
				*dst = &s
			}
		}
	}
	setPtrBool := func(dst **bool, key string) {
		if *dst == nil {
			if b, ok := harnessOptBool(in.HarnessOptions, key); ok {
				*dst = &b
			}
		}
	}
	setPtrInt := func(dst **int, key string) {
		if *dst == nil {
			if n, ok := harnessOptInt(in.HarnessOptions, key); ok {
				*dst = &n
			}
		}
	}
	setStr := func(dst *string, oldVal, key string) {
		if s, ok := harnessOptString(in.HarnessOptions, key); ok {
			if *dst == "" || (old != nil && *dst == oldVal) {
				*dst = s
			}
		}
	}
	setPtrStr(&in.OpusModel, "opus_model")
	setPtrStr(&in.SonnetModel, "sonnet_model")
	setPtrStr(&in.HaikuModel, "haiku_model")
	setPtrStr(&in.FableModel, "fable_model")
	setPtrBool(&in.SubagentForce, "subagent_force")
	setPtrBool(&in.CatalogOnly, "catalog_only")
	setPtrInt(&in.CompactWindow, "compact_window")
	setPtrInt(&in.MaxContext, "max_context")
	var oldSmall, oldSub, oldCustom, oldCustomName, oldCustomDesc string
	if old != nil {
		oldSmall, oldSub = old.SmallModel, old.SubagentModel
		oldCustom, oldCustomName, oldCustomDesc = old.CustomModel, old.CustomModelName, old.CustomModelDescription
	}
	setStr(&in.SmallModel, oldSmall, "small_model")
	setStr(&in.SubagentModel, oldSub, "subagent_model")
	setStr(&in.CustomModel, oldCustom, "custom_model")
	setStr(&in.CustomModelName, oldCustomName, "custom_model_name")
	setStr(&in.CustomModelDescription, oldCustomDesc, "custom_model_description")
}

// syncClaudeHarnessOptions rebuilds the 13 legacy Claude keys inside l.HarnessOptions from l's final top-level
// fields, deleting any cleared or zeroed keys so they never resurrect across SQLite round-trips.
func syncClaudeHarnessOptions(l *StoredLauncher) {
	if l.HarnessOptions != nil {
		for _, k := range claudeLegacyOptionKeys {
			delete(l.HarnessOptions, k)
		}
	}
	set := func(k string, v any) {
		if l.HarnessOptions == nil {
			l.HarnessOptions = map[string]any{}
		}
		l.HarnessOptions[k] = v
	}
	if l.OpusModel != "" {
		set("opus_model", l.OpusModel)
	}
	if l.SonnetModel != "" {
		set("sonnet_model", l.SonnetModel)
	}
	if l.HaikuModel != "" {
		set("haiku_model", l.HaikuModel)
	}
	if l.FableModel != "" {
		set("fable_model", l.FableModel)
	}
	if l.SmallModel != "" {
		set("small_model", l.SmallModel)
	}
	if l.SubagentModel != "" {
		set("subagent_model", l.SubagentModel)
	}
	if l.SubagentForce {
		set("subagent_force", true)
	}
	if l.CatalogOnly {
		set("catalog_only", true)
	}
	if l.CustomModel != "" {
		set("custom_model", l.CustomModel)
	}
	if l.CustomModelName != "" {
		set("custom_model_name", l.CustomModelName)
	}
	if l.CustomModelDescription != "" {
		set("custom_model_description", l.CustomModelDescription)
	}
	if l.CompactWindow != 0 {
		set("compact_window", l.CompactWindow)
	}
	if l.MaxContext != 0 {
		set("max_context", l.MaxContext)
	}
	if len(l.HarnessOptions) == 0 {
		l.HarnessOptions = nil
	}
}

// Normalized reconciles additive Model A fields (Harness, Protocol, HarnessOptions) with legacy fields.
func (in LauncherInput) Normalized() LauncherInput {
	in.EndpointID = strings.TrimSpace(in.EndpointID)
	in.Harness = strings.ToLower(strings.TrimSpace(in.Harness))
	in.Protocol = strings.ToLower(strings.TrimSpace(in.Protocol))
	if in.Harness != "" {
		if in.Harness == harnesspolicy.DirectAPIHarnessID || in.Harness == "api" {
			in.Kind = "api"
			in.Agent = ""
		} else {
			if in.Kind == "" {
				in.Kind = "launcher"
			}
			if in.Agent == "" {
				in.Agent = in.Harness
			}
		}
	}
	if in.Protocol != "" && in.API == "" {
		in.API = in.Protocol
	}
	applyClaudeHarnessOptionsToInput(&in, nil)
	return in
}

func (in LauncherInput) Check() error {
	in = in.Normalized()
	if proto.IsExternalLauncher(in.Name) {
		return i18n.Err("external-adapter.purpose_unsupported")
	}
	if in.Kind != "" && in.Kind != "api" && in.Kind != "launcher" {
		return i18n.Err("assistant-models_launchers.err_kind")
	}
	desc, harnessOK := harnesspolicy.ResolveHarness(in.Kind, in.Agent)
	if !harnessOK {
		return i18n.Err("assistant-models_launchers.err_kind")
	}
	if in.API != "" {
		drv, ok := modelproto.Resolve(in.API)
		if !ok {
			return i18n.Err("assistant-models_launchers.err_api")
		}
		if in.Kind != "api" && drv.ID() == proto.ProtocolOpenAIChat && !harnesspolicy.SupportsProtocol(desc.ID, proto.ProtocolOpenAIChat) {
			return i18n.Err("assistant-models_launchers.err_chat_launcher")
		}
		if in.Kind != "api" && drv.ID() == proto.ProtocolOpenAIResponses && !harnesspolicy.SupportsProtocol(desc.ID, proto.ProtocolOpenAIResponses) {
			return i18n.Err("assistant-models_launchers.err_claude_messages")
		}
		if in.Protocol != "" && !harnesspolicy.SupportsProtocol(desc.ID, drv.ID()) {
			return ValidateLauncherInput(in, nil, nil)
		}
	}
	if in.Auth != "" && in.Auth != "api_key" && in.Auth != "bearer" {
		return i18n.Err("assistant-models_launchers.err_auth")
	}
	if keyGiven(in.APIKey) && keyGiven(in.APIKeyReference) {
		return i18n.Err("assistant-models_launchers.err_key_value_or_reference")
	}
	for m, ref := range in.MachineKeyReferences {
		if keyGiven(ref) && keyGiven(in.MachineKeys[m]) {
			return i18n.Err("assistant-models_launchers.err_key_value_or_reference")
		}
	}
	if in.Kind == "api" && (len(in.Args) != 0 || in.SmallModel != "" || in.SubagentModel != "" || in.CustomModel != "") {
		return i18n.Err("assistant-models_launchers.err_api_launch_fields")
	}
	for _, v := range []struct{ name, value string }{{"err_subagent_model_long", in.SubagentModel}, {"err_custom_model_long", in.CustomModel}} {
		if len(strings.TrimSpace(v.value)) > 200 {
			return i18n.Err("assistant-models_launchers." + v.name)
		}
	}
	if in.CustomModelName == "" && in.CustomModelDescription != "" {
		return i18n.Err("assistant-models_launchers.err_custom_model_name")
	}
	if !ValidManagedLauncherName(in.Name) {
		return i18n.Err("assistant-models_launchers.err_name")
	}
	if in.DisplayName != nil {
		if d := strings.TrimSpace(*in.DisplayName); utf8.RuneCountInString(d) > MaxDisplayName || strings.IndexFunc(d, unicode.IsControl) >= 0 {
			return i18n.Err("assistant-models_launchers.err_display_name")
		}
	}
	if in.EndpointID == "" && (strings.TrimSpace(in.BaseURL) != "" || desc.RequiresBaseURL) {
		if err := CheckGateway(in.BaseURL); err != nil {
			return err
		}
	}
	if err := in.CheckProvider(); err != nil {
		return err
	}
	if len(in.HarnessOptions) > 0 {
		if issues := harnesspolicy.ValidateHarnessOptions(desc.ID, in.HarnessOptions); len(issues) > 0 {
			return &proto.ValidationError{Code: "validation_failed", Issues: issues}
		}
	}
	if strings.TrimSpace(in.Model) == "" {
		return i18n.Err("assistant-models_launchers.err_model_required")
	}
	for _, a := range in.Args {
		if !strings.HasPrefix(a, "-") {
			return i18n.Err("assistant-models_launchers.err_arg_dash", i18n.Args{"arg": strconv.Quote(a)})
		}
	}
	return nil
}

var (
	ErrChatProtocolChange = i18n.Err("assistant-models_launchers.err_chat_protocol_change")
	ErrChatLaunchSettings = i18n.Err("assistant-models_launchers.err_chat_launch_settings")
)

var managedLauncherName = lazyre.New(`^[A-Za-z_][A-Za-z0-9_-]*$`)

// reservedLauncherNames are taken by claude itself and the /api/v1/launchers/<word> routes.
var reservedLauncherNames = []string{"claude", "descriptors", "presets", "test", "discover", "import", "health"}

// ReservedLauncherName reports whether the name is already used by the builtin launcher or a route.
func ReservedLauncherName(name string) bool {
	return slices.Contains(reservedLauncherNames, name)
}

// ValidManagedLauncherName checks the name syntax and the names already reserved.
func ValidManagedLauncherName(name string) bool {
	return managedLauncherName.MatchString(name) && !ReservedLauncherName(name)
}

// ValidEndpointID validates a ProviderEndpoint identifier (non-empty ASCII identifier, rejecting bare "ep_" and >128 chars).
func ValidEndpointID(id string) bool {
	if id == "" || len(id) > 128 || id == "ep_" {
		return false
	}
	return managedLauncherName.MatchString(id)
}

// PrepareLauncher applies the editor's changes while keeping omitted fields and never storing plaintext credentials.
func (d *Domain) PrepareLauncher(in LauncherInput, old *StoredLauncher, seal func(string) (string, error)) (StoredLauncher, error) {
	in = in.Normalized()
	applyClaudeHarnessOptionsToInput(&in, old)
	if in.Kind == "api" || proto.NormalizeProtocolID(in.API) == proto.ProtocolOpenAIChat && in.Kind == "api" {
		var proxy, noProxy string
		if old != nil {
			proxy, noProxy = old.Proxy, old.NoProxy
		}
		if in.Proxy != nil {
			proxy = *in.Proxy
		}
		if in.NoProxy != nil {
			noProxy = *in.NoProxy
		}
		if err := CheckAPITransport(in.Kind, proto.LegacyAPIString(proto.NormalizeProtocolID(in.API)), proxy, noProxy); err != nil {
			return StoredLauncher{}, err
		}
	}
	now := d.now().UTC()
	l := StoredLauncher{Created: now, Updated: now}
	if old != nil {
		l = *old
		l.Updated = now
	}
	if in.BaseEndpoint != nil {
		ep := *in.BaseEndpoint
		p := proto.NormalizeProtocolID(in.API)
		if p == "" {
			if desc, ok := harnesspolicy.ResolveHarness(in.Kind, in.Agent); ok {
				p = harnesspolicy.DefaultProtocolOf(desc.ID, ep.BaseURL)
			}
		}
		epBase := ep.BaseURLFor(p)
		if rawBase := strings.TrimSpace(in.BaseURL); rawBase != "" &&
			modelproto.NormalizeBaseURL(string(p), rawBase) != modelproto.NormalizeBaseURL(string(p), epBase) {
			return StoredLauncher{}, &proto.ValidationError{
				Code: "validation_failed",
				Issues: []proto.ValidationIssue{{
					Field:   "base_url",
					Code:    "conflicting_endpoint_and_base_url",
					Message: "base_url cannot be combined with endpoint_id; endpoint credentials are bound to the endpoint's own URL.",
					Hint:    "Omit base_url to reuse the endpoint's URL, or omit endpoint_id to create a new endpoint.",
				}},
			}
		}
		rebind := old != nil && ep.ID != cmp.Or(old.EndpointID, DefaultEndpointID(old.Name))
		l.EndpointID = ep.ID
		if rebind || l.KeySealed == "" {
			l.KeySealed = ep.KeySealed
		}
		if rebind || l.HeadersSealed == "" {
			l.HeadersSealed = ep.HeadersSealed
		}
		if rebind || l.EnvSealed == "" {
			l.EnvSealed = ep.EnvSealed
		}
		in.BaseURL = epBase
		if rebind {
			if in.Auth == "" {
				in.Auth = string(ep.Auth)
			}
			if in.Proxy == nil {
				l.Proxy = ep.Proxy
			}
			if in.NoProxy == nil {
				l.NoProxy = ep.NoProxy
			}
			if in.TimeoutMS == nil {
				l.TimeoutMS = ep.TimeoutMS
			}
			if in.Models == nil {
				l.Models = slices.Clone(ep.Models)
			}
			l.Preset = ep.Preset
			l.Source = ep.Source
			l.ViaMachine = ep.ViaMachine
		} else {
			if in.Auth == "" && ep.Auth != "" {
				in.Auth = string(ep.Auth)
			}
			if in.Proxy == nil && ep.Proxy != "" {
				l.Proxy = ep.Proxy
			}
			if in.NoProxy == nil && ep.NoProxy != "" {
				l.NoProxy = ep.NoProxy
			}
			if in.TimeoutMS == nil && ep.TimeoutMS != 0 {
				l.TimeoutMS = ep.TimeoutMS
			}
			if in.Models == nil && len(l.Models) == 0 && len(ep.Models) > 0 {
				l.Models = slices.Clone(ep.Models)
			}
			if l.Preset == "" {
				l.Preset = ep.Preset
			}
			if l.Source == "" {
				l.Source = ep.Source
			}
			if l.ViaMachine == "" {
				l.ViaMachine = ep.ViaMachine
			}
		}
	}
	if in.EndpointID != "" {
		l.EndpointID = in.EndpointID
	}
	if l.HarnessOptions != nil {
		l.HarnessOptions = maps.Clone(l.HarnessOptions)
	}
	if len(in.HarnessOptions) > 0 {
		if l.HarnessOptions == nil {
			l.HarnessOptions = map[string]any{}
		}
		for k, val := range in.HarnessOptions {
			if s, ok := val.(string); ok && strings.TrimSpace(s) == "" {
				delete(l.HarnessOptions, k)
			} else {
				l.HarnessOptions[k] = val
			}
		}
	}
	l.Name, l.BaseURL, l.Model, l.SmallModel = in.Name, strings.TrimRight(strings.TrimSpace(in.BaseURL), "/"),
		strings.TrimSpace(in.Model), strings.TrimSpace(in.SmallModel)
	l.SubagentModel, l.CustomModel = strings.TrimSpace(in.SubagentModel), strings.TrimSpace(in.CustomModel)
	l.CustomModelName, l.CustomModelDescription = strings.TrimSpace(in.CustomModelName), strings.TrimSpace(in.CustomModelDescription)
	l.Kind = in.Kind
	desc, descOK := harnesspolicy.ResolveHarness(in.Kind, in.Agent)
	switch {
	case in.Kind == "api":
		l.Agent = ""
	case descOK && desc.Kind == "cli":
		if u, ok := harnesspolicy.UnnamedEngine(); ok && desc.ID == u.ID {
			l.Agent = ""
		} else {
			l.Agent = desc.ID
		}
	case in.Agent != "":
		l.Agent = in.Agent
	}
	// Resolve canonical protocol for storage (preserving legacy api spellings).
	if in.API != "" {
		if drv, ok := modelproto.Resolve(in.API); ok {
			if descOK && desc.Kind == "cli" && !harnesspolicy.SupportsProtocol(desc.ID, drv.ID()) && in.Protocol == "" {
				if old != nil && old.AgentType() == desc.ID && harnesspolicy.SupportsProtocol(desc.ID, proto.NormalizeProtocolID(old.API)) {
					l.API = old.API
				} else {
					l.API = proto.LegacyAPIString(harnesspolicy.DefaultProtocolOf(desc.ID, l.BaseURL))
				}
			} else {
				l.API = proto.LegacyAPIString(drv.ID())
			}
		} else {
			l.API = in.API
		}
	} else if old == nil && descOK {
		if p := harnesspolicy.DefaultProtocolOf(desc.ID, l.BaseURL); p != "" && p != proto.ProtocolAnthropicMessages {
			l.API = proto.LegacyAPIString(p)
		}
	}
	// Stored as the agent reaches it (the address Test connection called): a pasted ".../v1" would run as /v1/v1/messages.
	l.BaseURL = l.LaunchBaseURL()
	l.Args = in.Args
	if in.Preset != "" {
		l.Preset = in.Preset
	}
	if in.DisplayName != nil {
		l.DisplayName = strings.TrimSpace(*in.DisplayName)
	}
	switch {
	case l.API == "responses" || l.API == "chat": // always goes as Bearer: nothing to keep
		l.Auth = ""
	case in.Auth == "bearer":
		l.Auth = in.Auth
	case in.Auth == "api_key":
		l.Auth = ""
	} // no auth in the request (an app from before it): a change keeps what is stored
	if in.APIKey != nil && strings.TrimSpace(*in.APIKey) != "" {
		sealed, err := seal(strings.TrimSpace(*in.APIKey))
		if err != nil {
			return l, err
		}
		l.KeySealed = sealed
	}
	if in.KeyRefSealed != "" {
		l.KeySealed = in.KeyRefSealed
	}
	in.applyProvider(&l)
	syncClaudeHarnessOptions(&l)
	if l.CatalogOnly {
		if !descOK || !desc.SupportsCatalogOnly {
			return StoredLauncher{}, &proto.ValidationError{Code: "validation_failed", Issues: []proto.ValidationIssue{{
				Field: "catalog_only", Code: "catalog_only_unsupported",
				Message: "Harness " + cmp.Or(desc.ID, l.AgentType()) + " does not support catalog_only.",
			}}}
		}
		if len(l.Args) > 0 || l.Kind == "api" || !l.MessagesBase() || l.BaseURL == "" || !slices.ContainsFunc(l.Models, func(m proto.ProviderModel) bool { return m.ID == l.Model }) {
			return StoredLauncher{}, i18n.Err("assistant-models_launchers.err_model_required")
		}
	}
	if in.ViaMachine != nil {
		l.ViaMachine = strings.TrimSpace(*in.ViaMachine)
	}
	if l.Kind != "api" {
		l.ViaMachine = "" // only a direct API connection's requests are the manager's to send
	}
	// A bypass list that is the gateway's host alone (iOS's Proxy › No Proxy) follows the gateway to a new address: the
	// web form and an import send it back as it was, and the old host would leave the new gateway on the proxy (#6238).
	if old != nil && l.BaseURL != old.BaseURL && onlyHost(l.NoProxy, GatewayHost(old.BaseURL)) {
		l.NoProxy = GatewayHost(l.BaseURL)
	}
	if in.Headers != nil { // left out keeps them, "" clears them
		l.HeadersSealed = ""
		if hd := strings.TrimSpace(*in.Headers); hd != "" {
			sealed, err := seal(hd)
			if err != nil {
				return l, err
			}
			l.HeadersSealed = sealed
		}
	}
	if l.Kind != "api" && l.HeadersSealed != "" {
		if desc, ok := harnesspolicy.DescriptorOf(l.AgentType()); !ok || !desc.SupportsCustomHeaders {
			return StoredLauncher{}, ErrRuntimeHeaders
		}
	}
	if in.Env != nil { // left out keeps it, "" clears it
		l.EnvSealed = ""
		if env := strings.TrimSpace(*in.Env); env != "" {
			sealed, err := seal(env)
			if err != nil {
				return l, err
			}
			l.EnvSealed = sealed
		}
	}
	if l.Kind == "api" && l.API == "chat" && (l.EnvSealed != "" || l.TimeoutMS != 0 || l.CompactWindow != 0 || l.MaxContext != 0 ||
		l.OpusModel != "" || l.SonnetModel != "" || l.HaikuModel != "" || l.FableModel != "" || l.SubagentForce) {
		return StoredLauncher{}, ErrChatLaunchSettings
	}
	if err := in.ApplyScope(&l, old == nil, len(in.Assign) > 0); err != nil {
		return StoredLauncher{}, err
	}
	l.APIKey, l.Headers, l.HasHeaders, l.Env, l.HasEnv = "", "", false, "", false
	l.Withheld, l.Rev = false, ""
	// A speed-only edit does not replace the executable configuration published to nodes.
	if old != nil && in.Speed != nil && len(in.MachineKeys) == 0 && len(in.MachineKeyReferences) == 0 {
		before := *old
		before.Updated, before.Speed = l.Updated, l.Speed
		if reflect.DeepEqual(before, l) {
			l.Updated = old.Updated
		}
	}
	return l, nil
}

func (in LauncherInput) EditsContext() bool {
	return in.ContextPolicy != nil || in.ModelContextPolicies != nil || in.ContextModels != nil
}

func (l StoredLauncher) effectiveProtocol() proto.ProtocolID {
	desc, ok := harnesspolicy.ResolveHarness(l.Kind, l.Agent)
	p := proto.NormalizeProtocolID(l.API)
	if ok && p != "" && harnesspolicy.SupportsProtocol(desc.ID, p) {
		return p
	}
	if ok {
		return harnesspolicy.DefaultProtocolOf(desc.ID, l.BaseURL)
	}
	return cmp.Or(p, proto.ProtocolAnthropicMessages)
}

// SameContextCatalog reports whether the saved launcher can supply catalog evidence for the proposed settings.
// Scope is checked separately for each computer.
func (l StoredLauncher) SameContextCatalog(old StoredLauncher) bool {
	if l.Name != old.Name || l.AgentType() != old.AgentType() || !slices.Equal(l.Args, old.Args) ||
		cmp.Or(l.Kind, "launcher") != cmp.Or(old.Kind, "launcher") || l.effectiveProtocol() != old.effectiveProtocol() ||
		l.LaunchBaseURL() != old.LaunchBaseURL() || l.Proxy != old.Proxy || l.NoProxy != old.NoProxy ||
		l.BearerAuth() != old.BearerAuth() || l.KeySealed != old.KeySealed || l.HeadersSealed != old.HeadersSealed || l.EnvSealed != old.EnvSealed ||
		l.CatalogOnly != old.CatalogOnly || l.CustomModel != old.CustomModel || l.SmallModel != old.SmallModel ||
		l.OpusModel != old.OpusModel || l.SonnetModel != old.SonnetModel || l.HaikuModel != old.HaikuModel || l.FableModel != old.FableModel {
		return false
	}
	// A static or engine-provided catalog uses only the explicit capability declarations from Catalog.
	spec := func(l StoredLauncher) proto.CatalogSpec {
		v := *cmp.Or(l.Catalog, &proto.CatalogSpec{})
		if l.CatalogOnly || v.Source.Kind == "" {
			v = proto.CatalogSpec{ContextModels: v.ContextModels}
		}
		if len(v.ContextModels) == 0 {
			v.ContextModels = nil
		}
		return v
	}
	return reflect.DeepEqual(spec(l), spec(old)) && (!l.CatalogOnly || slices.EqualFunc(l.Models, old.Models, func(a, b proto.ProviderModel) bool {
		return a.ID == b.ID && a.ContextWindow == b.ContextWindow && a.MaxOutputTokens == b.MaxOutputTokens &&
			a.DefaultEffort == b.DefaultEffort && a.NoEffort == b.NoEffort && slices.Equal(a.Efforts, b.Efforts) && slices.Equal(a.AllEfforts, b.AllEfforts)
	}))
}

// CheckContext validates policy edits against declarations and exact model rows reported by the launcher.
func (in LauncherInput) CheckContext(l StoredLauncher, read func() proto.LauncherModels) error {
	if !in.EditsContext() {
		return nil
	}
	configured := make(map[string]proto.ContextPolicy, len(l.ModelContextPolicies)+1)
	if !contextpolicy.Empty(l.ContextPolicy) {
		configured[l.Model] = proto.ContextPolicy{}
	}
	for model, policy := range l.ModelContextPolicies {
		if !contextpolicy.Empty(&policy) {
			configured[model] = policy
		}
	}
	if len(configured) > 0 && l.Kind == "api" {
		return contextpolicy.Refuse(contextpolicy.Unsupported)
	}
	var catalog proto.LauncherModels
	for _, model := range slices.Sorted(maps.Keys(configured)) {
		var capability *proto.ModelContextCapability
		revision := l.Revision()
		if l.Catalog != nil {
			if declared, ok := l.Catalog.ContextModels[model]; ok {
				capability = &declared
			}
		}
		policy := configured[model]
		effort := l.Effort
		if i := slices.IndexFunc(l.Models, func(m proto.ProviderModel) bool { return m.ID == model }); i >= 0 {
			effort = cmp.Or(l.Models[i].DefaultEffort, effort)
		}
		if capability == nil {
			if read != nil {
				catalog, read = read(), nil
			}
			_, row := matchSelection(catalog.Models, model, false, false)
			if contextpolicy.MatchesModel(row, model) {
				capability, revision, effort = row.ContextCapability, catalog.CatalogFingerprint, cmp.Or(effort, row.DefaultEffort)
			}
		}
		if _, err := contextpolicy.Bind(l.Name, model, effort, revision, capability, nil,
			contextpolicy.Layer{Policy: &policy, Source: contextpolicy.LauncherModelDefault},
			contextpolicy.Layer{Policy: l.ContextPolicy, Source: contextpolicy.LauncherDefault}); err != nil {
			return err
		}
	}
	return nil
}

// keyGiven: a key or reference that is there (nil and blank are not).
func keyGiven(v *string) bool { return v != nil && strings.TrimSpace(*v) != "" }

// EnvValue is the last value a provider's env (one NAME=value a line, checkEnv) gives name, read as the node's envLine
// reads it: quotes dropped, a trailing " # …" comment of an unquoted value dropped.
func EnvValue(env, name string) (string, bool) {
	value, found := "", false
	for _, line := range strings.Split(env, "\n") {
		line = exportPrefix.ReplaceAllString(strings.TrimSpace(line), "")
		k, v, ok := strings.Cut(line, "=")
		if !ok || strings.TrimSpace(k) != name {
			continue
		}
		rest := strings.TrimLeft(v, " \t")
		switch {
		case rest != v && strings.HasPrefix(rest, "#"):
			v = "" // `A= # a note`: empty, as in a shell
		case rest != "" && (rest[0] == '"' || rest[0] == '\'') && strings.IndexByte(rest[1:], rest[0]) >= 0:
			v = rest[1 : strings.IndexByte(rest[1:], rest[0])+1]
		default:
			v = rest
			for _, sep := range []string{" #", "\t#"} {
				if i := strings.Index(v, sep); i >= 0 {
					v = v[:i]
				}
			}
		}
		value, found = strings.TrimSpace(v), true
	}
	return value, found
}

// Previous resolves an update under the save lock. Approval cards and
// gateway discovery pin their original revision across the wait.
func (in LauncherInput) Previous(list []StoredLauncher, update bool) (*StoredLauncher, error) {
	in = in.Normalized()
	i := slices.IndexFunc(list, func(l StoredLauncher) bool { return l.Name == in.Name })
	if !update {
		if i >= 0 {
			return nil, i18n.Err("assistant-models_launchers.err_name_taken", i18n.Args{"name": in.Name})
		}
		return nil, nil
	}
	if i < 0 {
		return nil, i18n.Err("assistant-models_launchers.err_not_managed")
	}
	old := list[i]
	if in.ExpectedRevision != "" && old.Revision() != in.ExpectedRevision {
		return nil, approval.ErrStale
	}
	if old.Kind == "api" && proto.NormalizeProtocolID(old.API) == proto.ProtocolOpenAIChat && proto.NormalizeProtocolID(in.API) != proto.ProtocolOpenAIChat {
		return nil, ErrChatProtocolChange
	}
	return &old, nil
}
