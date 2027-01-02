package models

import (
	"cmp"
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/shannon0321/jarvis/server/internal/approval"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/modelproto"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// LauncherControl connects the settings tool to the Web editor's transactions
// and the Manager's native owner approval coordinator.
type LauncherControl struct {
	LocalModels  func(ctx context.Context, name, want string) (string, proto.LauncherModels, error)
	Approve      func(context.Context, proto.Interaction, approval.Operation) (approval.Outcome, error)
	Random       func(int) string
	Validate     func(context.Context, LauncherInput) error
	KnownMachine func(context.Context, string) bool
	CheckContext func(context.Context, LauncherInput, *StoredLauncher, StoredLauncher) error
	Save         func(context.Context, LauncherInput, *StoredLauncher) (StoredLauncher, error)
	Delete       func(context.Context, string, string) (bool, int, error)
	Taken        func(context.Context, []StoredLauncher, string) bool
	// Main is the launcher the main conversation runs on: removing it would leave the main conversation nothing to run
	// on, so remove refuses it until the main conversation is switched to another (assistant.launcher checks that one).
	Main func(context.Context) string

	// Seal checks and seals an approved input's key references before Save, as POST and PUT /api/v1/launchers do.
	Seal func(context.Context, *LauncherInput, bool) error
	// Lock is the models lock that launchers.hidden changes under (RestoreLauncher).
	Lock sync.Locker
	// ImportPreview and Import are GET and POST /api/v1/launchers/import: a computer's shell aliases as providers,
	// their keys read from that computer, never from the call.
	ImportPreview func(context.Context, string, string) ([]ImportedProvider, error)
	Import        func(context.Context, ImportRequest) (ImportResult, error)
}

// mainLauncher: name is the launcher the main conversation runs on.
func (c LauncherControl) mainLauncher(ctx context.Context, name string) bool {
	return c.Main != nil && name != "" && c.Main(ctx) == name
}

func LauncherSetting() assistantwire.Setting {
	return assistantwire.Setting{
		Key:     "launchers",
		Title:   "Launchers",
		Actions: []string{"list", "endpoints", "get", "add", "set", "sync", "remove", "test", "restore", "import"},
		DryRun:  assistantwire.DryRunSupported,
		About:   "Manage reusable provider endpoints and CLI harness bindings (claude, codex, agy, direct_api). Supports dry_run:true preview, 1-shot inline add, endpoint_id reuse, and structured validation errors. Use describe for live harness capabilities.",
		Value:   "{name, endpoint_id?, harness?, protocol?, display_name?, share?, scope_machines?, own_service?, catalog_only?, delivery?, base_url?, key_mode?, models?, harness_options?, tier models, speed?, context_policy?, model_context_policies?, proxy?, no_proxy?, timeout_ms?, header_names?, env_names?, machine_key_modes?}; add takes name + model + (base_url or endpoint_id), infers protocol from harness, defaults own_service to use; dry_run:true previews without a card; test takes {name, models?}; restore {name}; import {machine, alias?, hide_aliases?}. Never supply credentials.",
	}
}

func buildLauncherDescribeData() prompts.SettingsLaunchersData {
	descs := harnesspolicy.Descriptors()
	harnesses := make([]prompts.SettingsLaunchersHarness, 0, len(descs))
	for _, d := range descs {
		opts := make([]prompts.SettingsLaunchersOption, 0, len(d.OptionFields))
		for _, o := range d.OptionFields {
			opts = append(opts, prompts.SettingsLaunchersOption{
				Key:         o.Key,
				Type:        o.Type,
				Enum:        strings.Join(o.Enum, "|"),
				Description: o.Description,
			})
		}
		harnesses = append(harnesses, prompts.SettingsLaunchersHarness{
			ID:              d.ID,
			DisplayName:     d.DisplayName,
			Kind:            d.Kind,
			Protocols:       strings.Join(protocolIDStrings(d.SupportedProtocols), ", "),
			DefaultProtocol: string(d.DefaultProtocol),
			AuthSchemes:     strings.Join(authSchemeStrings(d.AuthSchemes), ", "),
			Efforts:         strings.Join(d.EffortLevels, ", "),
			StartSpeeds:     strings.Join(d.StartSpeeds, ", "),
			CustomHeaders:   d.SupportsCustomHeaders,
			CatalogOnly:     d.SupportsCatalogOnly,
			OwnService:      d.SupportsOwnService,
			Options:         opts,
		})
	}
	return prompts.SettingsLaunchersData{
		Harnesses: harnesses,
		Protocols: strings.Join(modelproto.IDStrings(), ", "),
	}
}

// Only public fields travel in the settings tool. In particular neither
// LauncherInput nor a stored provider can be deserialized from a tool call.
type launcherPatch struct {
	Name           string         `json:"name"`
	Display        *string        `json:"display_name"`
	EndpointID     string         `json:"endpoint_id"`
	Harness        string         `json:"harness"`
	Protocol       string         `json:"protocol"`
	Kind           string         `json:"kind"`
	Agent          string         `json:"agent"`
	API            string         `json:"api"`
	Auth           string         `json:"auth"`
	Model          string         `json:"model"`
	Base           *string        `json:"base_url"`
	KeyMode        string         `json:"key_mode"`
	Share          *string        `json:"share"`
	Machines       *[]string      `json:"scope_machines"`
	Delivery       *string        `json:"delivery"`
	OwnService     *string        `json:"own_service"`
	Catalog        *bool          `json:"catalog_only"`
	HarnessOptions map[string]any `json:"harness_options"`
	launcherFields
}

var (
	allowedTopKeys = []string{"action", "dry_run", "id", "key", "value"}
	allowedValKeys = []string{
		"name", "display_name", "endpoint_id", "harness", "protocol", "kind", "agent", "api", "auth", "model",
		"base_url", "key_mode", "share", "scope_machines", "delivery", "own_service", "catalog_only", "harness_options",
		"context_policy", "model_context_policies", "models", "small_model", "subagent_model", "subagent_force",
		"opus_model", "sonnet_model", "haiku_model", "fable_model", "proxy", "no_proxy", "timeout_ms",
		"compact_window", "max_context", "speed", "effort", "header_names", "env_names", "machine_key_modes",
	}
	immutableOnSet = []string{"agent", "harness", "endpoint_id", "kind", "auth", "api", "protocol", "model"}
	validActions   = []string{"list", "endpoints", "get", "add", "set", "sync", "remove", "test", "restore", "import", "describe"}
)

func parseLauncherCall(raw []byte) (string, launcherPatch, bool, *proto.ValidationError) {
	var v launcherPatch
	if len(raw) > 1<<20 {
		return "", v, false, &proto.ValidationError{Code: "invalid_request", Issues: []proto.ValidationIssue{{
			Field: "", Code: "request_too_large", Message: "Request payload exceeds 1 MiB limit.",
		}}}
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		return "", v, false, &proto.ValidationError{Code: "invalid_request", Issues: []proto.ValidationIssue{{
			Field: "", Code: "invalid_json", Message: "Request body is not valid JSON.",
		}}}
	}
	var topIssues []proto.ValidationIssue
	for _, k := range sortedKeys(top) {
		if !slices.Contains(allowedTopKeys, k) {
			topIssues = append(topIssues, proto.ValidationIssue{
				Field: k, Code: "unknown_field", Message: fmt.Sprintf("Unknown argument %q.", k), AllowedValues: allowedTopKeys,
			})
		}
	}
	if len(topIssues) > 0 {
		return "", v, false, &proto.ValidationError{Code: "invalid_request", Issues: topIssues}
	}
	var req struct {
		Key    string          `json:"key"`
		Action string          `json:"action"`
		Value  json.RawMessage `json:"value"`
		ID     string          `json:"id"`
		DryRun bool            `json:"dry_run"`
	}
	strict := jsonv2.RejectUnknownMembers(true)
	if err := jsonv2.Unmarshal(raw, &req, strict); err != nil {
		return "", v, false, &proto.ValidationError{Code: "invalid_request", Issues: []proto.ValidationIssue{{
			Field: "", Code: "invalid_type", Message: err.Error(),
		}}}
	}
	if req.Key != "launchers" {
		return "", v, false, &proto.ValidationError{Code: "invalid_request", Issues: []proto.ValidationIssue{{
			Field: "key", Code: "invalid_key", Message: fmt.Sprintf("Expected key \"launchers\", got %q.", req.Key),
		}}}
	}
	if req.ID != "" {
		if len(req.Value) != 0 || !slices.Contains([]string{"get", "remove", "sync"}, req.Action) {
			return "", v, false, &proto.ValidationError{Code: "invalid_request", Issues: []proto.ValidationIssue{{
				Field: "id", Code: "invalid_id_usage", Message: "id may only be used with get, remove, or sync when value is omitted.",
			}}}
		}
		v.Name = req.ID
	}
	var fields map[string]json.RawMessage
	if len(req.Value) > 0 {
		if err := json.Unmarshal(req.Value, &fields); err != nil || len(fields) == 0 {
			return "", v, false, &proto.ValidationError{Code: "invalid_request", Issues: []proto.ValidationIssue{{
				Field: "value", Code: "invalid_value", Message: "value must be a non-empty JSON object.",
			}}}
		}
		var valIssues []proto.ValidationIssue
		for _, k := range sortedKeys(fields) {
			if !slices.Contains(allowedValKeys, k) {
				valIssues = append(valIssues, proto.ValidationIssue{
					Field: "value." + k, Code: "unknown_field", Message: fmt.Sprintf("Unknown launcher field %q.", k), AllowedValues: allowedValKeys,
				})
				continue
			}
			if string(fields[k]) == "null" {
				valIssues = append(valIssues, proto.ValidationIssue{
					Field: "value." + k, Code: "null_not_allowed", Message: fmt.Sprintf("Field %q cannot be null; omit it or pass an empty value.", k),
				})
				continue
			}
			if req.Action != "add" && slices.Contains(immutableOnSet, k) {
				valIssues = append(valIssues, proto.ValidationIssue{
					Field: "value." + k, Code: "immutable_field",
					Message: fmt.Sprintf("Field %q can only be set on add, not %s.", k, req.Action),
					Hint:    "Create a new binding or update the underlying endpoint instead.",
				})
			}
		}
		if len(valIssues) > 0 {
			return "", v, false, &proto.ValidationError{Code: "invalid_request", Issues: valIssues}
		}
		if err := jsonv2.Unmarshal(req.Value, &v, strict); err != nil {
			return "", v, false, &proto.ValidationError{Code: "invalid_request", Issues: []proto.ValidationIssue{{
				Field: "value", Code: "invalid_type", Message: err.Error(),
			}}}
		}
	}
	switch req.Action {
	case "", "list":
		if len(req.Value) != 0 || req.ID != "" {
			return "", v, false, &proto.ValidationError{Code: "invalid_request", Issues: []proto.ValidationIssue{{
				Field: "value", Code: "unexpected_value", Message: "list takes no value or id.",
			}}}
		}
		return "list", v, req.DryRun, nil
	case "endpoints":
		if len(req.Value) != 0 || req.ID != "" {
			return "", v, false, &proto.ValidationError{Code: "invalid_request", Issues: []proto.ValidationIssue{{
				Field: "value", Code: "unexpected_value", Message: "endpoints takes no value or id.",
			}}}
		}
		return "endpoints", v, req.DryRun, nil
	case "get":
		if len(fields) > 1 || (len(fields) == 1 && v.Name == "") {
			return "", v, false, &proto.ValidationError{Code: "invalid_request", Issues: []proto.ValidationIssue{{
				Field: "value", Code: "invalid_get", Message: "get takes only {\"name\":\"<launcher>\"} (or empty value to list).",
			}}}
		}
		return "get", v, req.DryRun, nil
	case "remove", "sync":
		if v.Name == "" || len(fields) > 1 {
			return "", v, false, &proto.ValidationError{Code: "invalid_request", Issues: []proto.ValidationIssue{{
				Field: "value.name", Code: "required", Message: req.Action + " requires {\"name\":\"<launcher>\"} (or id).",
			}}}
		}
		return req.Action, v, req.DryRun, nil
	case "add", "set":
		if req.Action == "set" && !req.DryRun && v.Name != "" && v.Speed != nil && len(fields) == 2 {
			return "speed", v, false, nil
		}
		var issues []proto.ValidationIssue
		if !ValidManagedLauncherName(v.Name) {
			issues = append(issues, proto.ValidationIssue{
				Field: "name", Code: "invalid_name",
				Message: "Invalid launcher name.",
				Hint:    "Must start with an ASCII letter or '_' and use only letters, digits, '_' or '-', avoiding reserved names.",
			})
		}
		if len(fields) < 2 {
			issues = append(issues, proto.ValidationIssue{
				Field: "value", Code: "missing_fields", Message: req.Action + " requires at least one field besides name.",
			})
		}
		if v.Base != nil {
			if err := CheckGateway(*v.Base); err != nil {
				issues = append(issues, proto.ValidationIssue{
					Field: "base_url", Code: "invalid_base_url", Message: i18n.English(err),
					Hint: "Use http(s)://host[:port][/path] without userinfo, query, or fragment.",
				})
			}
		}
		if req.Action == "add" {
			if v.Base != nil && strings.TrimSpace(v.EndpointID) != "" {
				issues = append(issues, proto.ValidationIssue{
					Field:   "base_url",
					Code:    "conflicting_endpoint_and_base_url",
					Message: "base_url cannot be specified when reusing an existing endpoint_id.",
					Hint:    "Omit base_url to use the endpoint's URL, or omit endpoint_id to create a new endpoint.",
				})
			}
			if v.Base == nil && strings.TrimSpace(v.EndpointID) == "" {
				issues = append(issues, proto.ValidationIssue{
					Field: "base_url", Code: "required",
					Message: "add requires either base_url (inline endpoint creation) or endpoint_id (reuse an existing endpoint).",
				})
			}
			if strings.TrimSpace(v.Model) == "" {
				issues = append(issues, proto.ValidationIssue{
					Field: "model", Code: "required", Message: "add requires a default model ID.",
				})
			}
			if v.Kind == "api" && v.Agent != "" {
				issues = append(issues, proto.ValidationIssue{
					Field: "agent", Code: "conflicting_kind_and_agent", Message: "kind:\"api\" cannot be combined with agent.",
				})
			}
		}
		if fields["key_mode"] != nil && v.KeyMode != "owner" && v.KeyMode != "placeholder" && v.KeyMode != "reference" {
			issues = append(issues, proto.ValidationIssue{
				Field: "key_mode", Code: "invalid_key_mode",
				Message:       "Invalid key_mode value.",
				AllowedValues: []string{"owner", "placeholder", "reference"},
			})
		}
		if !v.launcherFields.valid() {
			issues = append(issues, proto.ValidationIssue{
				Field: "value", Code: "invalid_launcher_fields",
				Message: "header_names and env_names must contain unique names, and machine_key_modes values must be owner, reference, or clear.",
			})
		}
		if len(issues) > 0 {
			return "", v, req.DryRun, &proto.ValidationError{Code: "validation_failed", Issues: issues}
		}
		return req.Action, v, req.DryRun, nil
	default:
		return "", v, req.DryRun, &proto.ValidationError{Code: "invalid_request", Issues: []proto.ValidationIssue{{
			Field: "action", Code: "unknown_action", Message: fmt.Sprintf("Unknown launchers action %q.", req.Action), AllowedValues: validActions,
		}}}
	}
}

func sortedKeys(m map[string]json.RawMessage) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func publicGateway(base string) string {
	if CheckGateway(base) != nil {
		return ""
	}
	return base
}

func launcherSummary(l StoredLauncher) map[string]any {
	key := "unset"
	if l.KeySealed != "" {
		key = "set"
	}
	base := publicGateway(l.BaseURL)
	desc, _ := harnesspolicy.ResolveHarness(l.Kind, l.Agent)
	harnessID := cmp.Or(desc.ID, l.AgentType())
	protocol := proto.NormalizeProtocolID(l.API)
	if protocol == "" {
		protocol = harnesspolicy.DefaultProtocolOf(harnessID, l.BaseURL)
	}
	out := map[string]any{
		"name":               l.Name,
		"display_name":       l.DisplayName,
		"endpoint_id":        cmp.Or(l.EndpointID, DefaultEndpointID(l.Name)),
		"harness":            harnessID,
		"protocol":           string(protocol),
		"kind":               cmp.Or(l.Kind, "launcher"),
		"agent":              l.AgentType(),
		"api":                l.API,
		"base_url":           base,
		"model":              l.Model,
		"api_key":            key,
		"catalog_only":       l.CatalogOnly,
		"share":              l.EffectiveShare(),
		"scope_machines":     append([]string{}, l.ScopeMachines...),
		"delivery":           l.EffectiveDelivery(),
		"own_service":        l.EffectiveOwnService(),
		"model_count":        len(l.Models),
		"headers":            sealedState(l.HeadersSealed),
		"env":                sealedState(l.EnvSealed),
		"default_in_catalog": slices.ContainsFunc(l.Models, func(m proto.ProviderModel) bool { return m.ID == l.Model }),
	}
	if len(l.HarnessOptions) > 0 {
		out["harness_options"] = l.HarnessOptions
	}
	return withEditorFields(l, out)
}

func endpointSummary(ep StoredEndpoint, bindings []string) map[string]any {
	key := "unset"
	if ep.KeySealed != "" {
		key = "set"
	}
	out := map[string]any{
		"id":           ep.ID,
		"display_name": ep.DisplayName,
		"base_url":     publicGateway(ep.BaseURL),
		"protocol":     string(ep.Protocol),
		"auth":         string(ep.Auth),
		"api_key":      key,
		"headers":      sealedState(ep.HeadersSealed),
		"env":          sealedState(ep.EnvSealed),
		"model_count":  len(ep.Models),
		"bindings":     append([]string{}, bindings...),
	}
	if len(ep.ProtocolRoutes) > 0 {
		out["protocol_routes"] = ep.ProtocolRoutes
	}
	return out
}

func launcherJSON(value any) string {
	b, _ := json.Marshal(value)
	return string(b)
}

func launcherResult(value any) proto.ToolResult {
	result := launcherJSON(value)
	out := proto.TextResult(result, false)
	out.StructuredContent = json.RawMessage(result)
	return out
}

func localLauncherResult(name, machine, speed string, catalog proto.LauncherModels) proto.ToolResult {
	type model struct {
		ID            string            `json:"id"`
		Speeds        []string          `json:"speeds,omitempty"`
		Efforts       []string          `json:"efforts,omitempty"`
		DefaultEffort string            `json:"default_effort,omitempty"`
		Resolved      string            `json:"resolved,omitempty"`
		Variants      map[string]string `json:"variants,omitempty"`
	}
	rows := make([]model, 0, len(catalog.Models))
	for _, m := range catalog.Models {
		rows = append(rows, model{m.ID, m.Speeds, m.Efforts, m.DefaultEffort, m.Resolved, m.Variants})
	}
	return launcherResult(map[string]any{"name": name, "machine": machine, "agent": catalog.Agent, "models": rows, "speed": speed, "locked": catalog.Locked})
}

func (d *Domain) ManageLaunchers(ctx context.Context, call assistantwire.ToolCall, raw json.RawMessage, c LauncherControl, lang i18n.Lang) proto.ToolResult {
	var asked struct {
		Action string `json:"action"`
	}
	if json.Unmarshal(raw, &asked) == nil && asked.Action == "describe" {
		return proto.TextResult(prompts.SettingsLaunchers(buildLauncherDescribeData()), false)
	}
	if req, test, ok := parseProbe(raw); test && ok {
		return d.probeLauncher(ctx, call.MachineID, req)
	}
	if res, done := d.launcherExtras(ctx, call, raw, c, lang); done {
		return res
	}
	action, v, dryRun, verr := parseLauncherCall(raw)
	if verr != nil {
		return ValidationToolResult(verr)
	}
	if action == "endpoints" {
		eps, byEP, err := d.ReadEndpoints(ctx)
		if err != nil {
			return proto.TextResult("launcher_store_unavailable", true)
		}
		rows := make([]map[string]any, 0, len(eps))
		for _, ep := range eps {
			rows = append(rows, endpointSummary(ep, byEP[ep.ID]))
		}
		return launcherResult(map[string]any{"endpoints": rows})
	}
	list, err := d.ReadStoredLaunchers(ctx)
	if err != nil {
		return proto.TextResult("launcher_store_unavailable", true)
	}
	if action == "list" || action == "get" && v.Name == "" {
		out := make([]map[string]any, 0, len(list))
		for _, l := range list {
			out = append(out, launcherSummary(l))
		}
		payload := map[string]any{"launchers": out}
		if eps, byEP, err := d.ReadEndpoints(ctx); err == nil {
			epRows := make([]map[string]any, 0, len(eps))
			for _, ep := range eps {
				epRows = append(epRows, endpointSummary(ep, byEP[ep.ID]))
			}
			payload["endpoints"] = epRows
		}
		return launcherResult(d.withHidden(ctx, payload))
	}
	i := slices.IndexFunc(list, func(l StoredLauncher) bool { return l.Name == v.Name })
	if action == "get" {
		if i >= 0 {
			return launcherResult(d.launcherDetail(ctx, list[i]))
		}
		machine, catalog, err := c.LocalModels(ctx, v.Name, call.MachineID)
		if err != nil {
			return proto.TextResult(i18n.English(err), true)
		}
		return localLauncherResult(v.Name, machine, d.LocalSpeed(ctx, v.Name), catalog)
	}
	if action == "speed" {
		if i >= 0 {
			action = "set"
		} else {
			if approval.Settings(ctx) == approval.OwnerOnly {
				return proto.TextResult("launcher_not_managed", true)
			}
			if err := d.SetLocalSpeed(ctx, c, v.Name, call.MachineID, *v.Speed); err != nil {
				return proto.TextResult(i18n.English(err), true)
			}
			return launcherResult(map[string]any{"name": v.Name, "speed": *v.Speed})
		}
	}
	var old *StoredLauncher
	if i >= 0 {
		old = &list[i]
	} else if action != "add" {
		return proto.TextResult("launcher_not_managed", true)
	}
	if action == "add" && (old != nil || c.Taken(ctx, list, v.Name)) {
		return proto.TextResult("launcher_name_taken", true)
	}
	var reusedEndpoint *StoredEndpoint
	if action == "add" && strings.TrimSpace(v.EndpointID) != "" {
		ep, err := d.ReadEndpoint(ctx, v.EndpointID)
		if err != nil {
			return proto.TextResult("launcher_store_unavailable", true)
		}
		if ep == nil {
			return ValidationToolResult(&proto.ValidationError{
				Code: "validation_failed",
				Issues: []proto.ValidationIssue{{
					Field:   "endpoint_id",
					Code:    "endpoint_not_found",
					Message: fmt.Sprintf("Provider endpoint %q does not exist.", v.EndpointID),
					Hint:    "Run action \"endpoints\" or \"list\" to view existing endpoint_id values.",
				}},
			})
		}
		reusedEndpoint = ep
	}
	in := v.input(old, reusedEndpoint)
	if action == "remove" && c.mainLauncher(ctx, v.Name) {
		return proto.TextResult("main_launcher_in_use", true)
	}
	if action == "sync" {
		if dryRun {
			return ValidationToolResult(&proto.ValidationError{Code: "invalid_request", Issues: []proto.ValidationIssue{{
				Field: "dry_run", Code: "dry_run_unsupported_for_action", Message: "sync fetches live gateway models and does not support dry_run.",
			}}})
		}
		return d.syncResult(ctx, c, *old)
	}
	if action != "remove" {
		pending := v.pending(in)
		var knownMachine func(string) bool
		if c.KnownMachine != nil {
			knownMachine = func(id string) bool { return c.KnownMachine(ctx, id) }
		}
		if ve := ValidateLauncherInput(pending, func(id string) bool { return reusedEndpoint != nil && reusedEndpoint.ID == id }, knownMachine); ve != nil {
			return ValidationToolResult(ve)
		}
		if err := c.Validate(ctx, pending); err != nil {
			if refusal, ok := contextpolicy.RefusalResult(err); ok {
				return refusal
			}
			return ValidationToolResult(AsValidationError(err, "", "validation_failed"))
		}
	}
	directSet := action == "set" && v.Base == nil && v.KeyMode == "" && !v.needsCard() && approval.Settings(ctx) != approval.OwnerOnly
	if directSet && !dryRun {
		saved, err := c.Save(ctx, in, old)
		if err != nil {
			if refusal, ok := contextpolicy.RefusalResult(err); ok {
				return refusal
			}
			return proto.TextResult("launcher_update_failed", true)
		}
		return launcherResult(map[string]any{"before": launcherSummary(*old), "after": launcherSummary(saved)})
	}
	if action == "add" && v.KeyMode == "" && reusedEndpoint == nil {
		v.KeyMode = "owner"
	}
	if v.KeyMode == "placeholder" {
		host := GatewayHost(in.BaseURL)
		ip, _ := netip.ParseAddr(host)
		if host != "localhost" && !ip.IsLoopback() {
			return proto.TextResult("loopback_gateway_required", true)
		}
	}
	var proposed StoredLauncher
	if action == "remove" {
		proposed = *old
	} else {
		proposed, err = d.PrepareLauncher(v.pending(in), old, pendingSeal)
		if err == nil && c.CheckContext != nil {
			err = c.CheckContext(ctx, in, old, proposed)
		}
		if err != nil {
			if refusal, ok := contextpolicy.RefusalResult(err); ok {
				return refusal
			}
			return ValidationToolResult(AsValidationError(err, "", "validation_failed"))
		}
	}
	ix := launcherApproval(lang, action, v.KeyMode, old, proposed)
	v.toCard(&ix, action, lang)
	if dryRun {
		cardFields := make([]string, 0, len(ix.Fields))
		for _, f := range ix.Fields {
			cardFields = append(cardFields, f.Key)
		}
		requiresApproval := !directSet && (approval.Settings(ctx) != approval.Direct || len(ix.Fields) > 0)
		preview := map[string]any{
			"dry_run":           true,
			"valid":             true,
			"action":            action,
			"requires_approval": requiresApproval,
			"card_fields":       cardFields,
			"reuses_endpoint":   reusedEndpoint != nil,
			"resolved":          launcherSummary(proposed),
		}
		return launcherResult(preview)
	}
	ix.ID, ix.MachineID, ix.SessionID = "ix_"+c.Random(16), call.MachineID, call.SessionID
	ix.CreatedAt = d.now()
	ix.ExpiresAt = ix.CreatedAt.Add(15 * time.Minute)
	apply := func(ctx context.Context, values map[string]string) (string, error) {
		if action == "remove" {
			if c.mainLauncher(ctx, v.Name) { // the main conversation moved onto it while the card waited
				return "", approval.ErrStale
			}
			_, status, err := c.Delete(ctx, v.Name, old.Revision())
			if err != nil {
				if errors.Is(err, approval.ErrStale) {
					return "", err
				}
				if status == 409 {
					return "", approval.ErrNotApplied
				}
				return "", errors.New("launcher_delete_failed")
			}
			return launcherJSON(map[string]any{"deleted": v.Name}), nil
		}
		if c.Validate(ctx, in) != nil {
			return "", approval.ErrStale
		}
		approved := in
		switch v.KeyMode {
		case "owner":
			key := strings.TrimSpace(values["api_key"])
			if key == "" || strings.IndexFunc(key, unicode.IsControl) >= 0 {
				return "", approval.ErrNotApplied
			}
			approved.APIKey = &key
		case "placeholder":
			local := "local"
			approved.APIKey = &local
		case "reference":
			ref, ok := typedValue(values, "api_key_reference")
			if !ok {
				return "", approval.ErrNotApplied
			}
			approved.APIKeyReference = &ref
		}
		if !v.fill(&approved, values) || c.Seal(ctx, &approved, old != nil) != nil {
			return "", approval.ErrNotApplied
		}
		if old != nil && approved.APIKey != nil && c.mainLauncher(ctx, v.Name) {
			// The main conversation runs on it: the new key (and gateway) answer before they are saved.
			if res := d.TestProvider(ctx, ProbeInput{Name: v.Name, BaseURL: approved.BaseURL, APIKey: *approved.APIKey}); !res.OK {
				return launcherJSON(map[string]any{"saved": false, "refused": "main_launcher_check_failed", "check": res}), nil
			}
		}
		saved, err := c.Save(ctx, approved, old)
		if err != nil {
			if errors.Is(err, approval.ErrStale) {
				return "", err
			}
			if code, details := contextpolicy.ErrorDetails(err); code != "" {
				return launcherJSON(map[string]any{"saved": false, "code": code, "details": details}), nil
			}
			return "", errors.New("launcher_save_failed")
		}
		updated, err := d.syncLauncher(ctx, c, saved)
		if err != nil {
			return launcherJSON(map[string]any{"saved": launcherSummary(saved), "sync": "failed"}), nil
		}
		return launcherJSON(map[string]any{"saved": launcherSummary(updated), "sync": "ok"}), nil
	}
	out, err := c.approve(ctx, ix, apply)
	if err != nil {
		return proto.TextResult("launcher_approval_failed", true)
	}
	result := proto.TextResult(out.Text, false)
	if json.Valid([]byte(out.Text)) {
		result.StructuredContent = json.RawMessage(out.Text)
	}
	return result
}

// Rehydrate the Web editor's required replacement fields; all optional
// settings remain patches. The save lock checks this exact revision.
func SpeedInput(old StoredLauncher, speed string) LauncherInput {
	return (launcherPatch{Name: old.Name, launcherFields: launcherFields{Speed: &speed}}).input(&old, nil)
}

func (v launcherPatch) input(old *StoredLauncher, ep *StoredEndpoint) LauncherInput {
	in := LauncherInput{
		EndpointID:     v.EndpointID,
		Harness:        v.Harness,
		Protocol:       v.Protocol,
		HarnessOptions: v.HarnessOptions,
		BaseEndpoint:   ep,
		Name:           v.Name,
		DisplayName:    v.Display,
		Kind:           v.Kind,
		Agent:          v.Agent,
		API:            v.API,
		Auth:           v.Auth,
		Model:          v.Model,
		CatalogOnly:    v.Catalog,
		ScopeInput:     ScopeInput{Share: v.Share, ScopeMachines: v.Machines, Delivery: v.Delivery, OwnService: v.OwnService},
	}
	in = in.Normalized()
	if old != nil {
		in.ExpectedRevision = old.Revision()
		in.EndpointID = old.EndpointID
		in.Kind, in.Agent, in.API, in.Auth = old.Kind, old.Agent, old.API, old.Auth
		in.Model, in.SmallModel, in.SubagentModel = old.Model, old.SmallModel, old.SubagentModel
		in.CustomModel, in.CustomModelName, in.CustomModelDescription = old.CustomModel, old.CustomModelName, old.CustomModelDescription
		in.BaseURL, in.Args = old.BaseURL, old.Args
	} else {
		if ep != nil {
			in.EndpointID = ep.ID
			p := proto.NormalizeProtocolID(in.API)
			if p == "" {
				if desc, ok := harnesspolicy.ResolveHarness(in.Kind, in.Agent); ok {
					p = harnesspolicy.DefaultProtocolOf(desc.ID, ep.BaseURL)
				}
			}
			in.BaseURL = ep.BaseURLFor(p)
			if in.Auth == "" {
				in.Auth = string(ep.Auth)
			}
		}
		if in.CatalogOnly != nil && *in.CatalogOnly && in.Models == nil {
			in.Models = &[]proto.ProviderModel{{ID: v.Model}}
		}
	}
	if v.Base != nil && ep == nil {
		in.BaseURL = *v.Base
	}
	v.launcherFields.apply(&in, old)
	return in
}

func (c LauncherControl) approve(ctx context.Context, ix proto.Interaction, apply func(context.Context, map[string]string) (string, error)) (approval.Outcome, error) {
	if approval.Settings(ctx) == approval.Direct && len(ix.Fields) == 0 {
		text, err := apply(ctx, nil)
		return approval.Outcome{Text: text}, err
	}
	return c.Approve(ctx, ix, approval.Operation{NativeOnly: true, Apply: func(ctx context.Context, r proto.Resolution) (string, error) {
		if !r.UserAllowed() {
			return "", approval.ErrStale
		}
		return apply(ctx, r.Values)
	}})
}

func launcherApproval(lang i18n.Lang, action, mode string, old *StoredLauncher, l StoredLauncher) proto.Interaction {
	ix := proto.Interaction{Kind: proto.IxPermission, ToolName: approval.LauncherTool, ToolTitle: i18n.T(lang, "assistant-settings_tool.title_launcher"), Private: true}
	key := i18n.T(lang, "assistant-settings_tool.launcher_keep")
	switch mode {
	case "owner":
		key = i18n.T(lang, "assistant-settings_tool.launcher_enter")
		ix.Fields = []proto.Field{{Key: "api_key", Label: i18n.T(lang, "assistant-settings_tool.launcher_key"), Secret: true}}
	case "placeholder":
		key = i18n.T(lang, "assistant-settings_tool.launcher_placeholder")
	case "reference":
		key = i18n.T(lang, "assistant-launcher_tool.reference")
		ix.Fields = []proto.Field{{Key: "api_key_reference", Label: i18n.T(lang, "assistant-launcher_tool.field_reference"), Secret: true}}
	}
	if action == "remove" {
		ix.Summary = i18n.T(lang, "assistant-settings_tool.launcher_remove", i18n.Args{"name": l.Name, "url": publicGateway(l.BaseURL)})
		return ix
	}
	change := i18n.T(lang, "assistant-settings_tool.launcher_add")
	if old != nil {
		change = i18n.T(lang, "assistant-settings_tool.launcher_change", i18n.Args{"url": publicGateway(old.BaseURL)})
	}
	ix.Summary = i18n.T(lang, "assistant-settings_tool.launcher_save", i18n.Args{
		"action": change, "name": l.Name, "display": l.DisplayName, "url": l.BaseURL, "key": key, "agent": l.AgentType(), "api": l.API, "model": l.Model,
		"scope": l.EffectiveShare(), "machines": strings.Join(l.ScopeMachines, ", "), "delivery": l.EffectiveDelivery(), "catalog": l.CatalogOnly})
	return ix
}

func (d *Domain) syncResult(ctx context.Context, c LauncherControl, old StoredLauncher) proto.ToolResult {
	saved, err := d.syncLauncher(ctx, c, old)
	if err != nil {
		return proto.TextResult("launcher_sync_failed", true)
	}
	return proto.TextResult(launcherJSON(map[string]any{"sync": "ok", "launcher": launcherSummary(saved)}), false)
}

func (d *Domain) syncLauncher(ctx context.Context, c LauncherControl, old StoredLauncher) (StoredLauncher, error) {
	found := d.DiscoverProvider(ctx, ProbeInput{Name: old.Name})
	if found.Error != "" || len(found.Models) == 0 {
		return old, approval.ErrNotApplied
	}
	// Match the editor: preserve hand-edited rows, fill missing metadata
	// and add newly discovered models. Never publish partial pagination.
	rows := slices.Clone(old.Models)
	byID := make(map[string]int, len(rows))
	for i, m := range rows {
		byID[m.ID] = i
	}
	for _, m := range found.Models {
		if i, ok := byID[m.ID]; ok {
			rows[i] = mergeDiscoveredMetadata(rows[i], m)
		} else {
			rows = append(rows, m)
		}
	}
	in := launcherPatch{Name: old.Name}.input(&old, nil)
	in.Models = &rows
	if err := in.Check(); err != nil {
		return old, err
	}
	return c.Save(ctx, in, &old)
}
