package models

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/modelproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// ValidationErrorJSON encodes err into compact JSON with guaranteed zero credential leakage.
func ValidationErrorJSON(err *proto.ValidationError) string {
	b, _ := json.Marshal(err)
	return string(b)
}

// ValidationToolResult renders a *proto.ValidationError as a structured tool error result.
func ValidationToolResult(err *proto.ValidationError) proto.ToolResult {
	raw := ValidationErrorJSON(err)
	res := proto.TextResult(raw, true)
	res.StructuredContent = json.RawMessage(raw)
	return res
}

// AsValidationError extracts a *proto.ValidationError from err, or wraps a plain/i18n error safely into one.
func AsValidationError(err error, defaultField, defaultCode string) *proto.ValidationError {
	if err == nil {
		return nil
	}
	var ve *proto.ValidationError
	if errors.As(err, &ve) {
		return ve
	}
	return &proto.ValidationError{
		Code: cmp.Or(defaultCode, "validation_failed"),
		Issues: []proto.ValidationIssue{{
			Field:   defaultField,
			Code:    cmp.Or(defaultCode, "invalid_value"),
			Message: i18n.English(err),
		}},
	}
}

func protocolIDStrings(ps []proto.ProtocolID) []string {
	out := make([]string, 0, len(ps))
	for _, p := range ps {
		out = append(out, string(p))
	}
	return out
}

func authSchemeStrings(as []proto.AuthScheme) []string {
	out := make([]string, 0, len(as))
	for _, a := range as {
		out = append(out, string(a))
	}
	return out
}

// ValidateLauncherInput validates a LauncherInput against the live harnesspolicy & modelproto registries,
// returning structured, field-level, secret-free issues.
func ValidateLauncherInput(in LauncherInput, endpointExists func(string) bool, knownMachine func(string) bool) *proto.ValidationError {
	in = in.Normalized()
	var issues []proto.ValidationIssue
	add := func(field, code, msg string, allowed []string, hint string) {
		issues = append(issues, proto.ValidationIssue{
			Field:         field,
			Code:          code,
			Message:       msg,
			AllowedValues: allowed,
			Hint:          hint,
		})
	}

	if proto.IsExternalLauncher(in.Name) {
		add("name", "external_launcher_forbidden", "External launcher identifiers cannot be saved as managed bindings.", nil, "")
	} else if !ValidManagedLauncherName(in.Name) {
		add("name", "invalid_name", "Launcher name must start with a letter or underscore, contain only ASCII letters, digits, '_' or '-', and avoid reserved route names.", nil, "Example: my-gateway-codex")
	}

	if in.Kind != "" && in.Kind != "api" && in.Kind != "launcher" && in.Kind != harnesspolicy.DirectAPIHarnessID {
		add("kind", "invalid_kind", "Unknown launcher kind.", []string{"launcher", "api"}, "Prefer setting \"harness\" directly.")
	}

	desc, harnessOK := harnesspolicy.ResolveHarness(in.Kind, in.Agent)
	if !harnessOK {
		add("harness", "unknown_harness", "Unknown harness.", harnesspolicy.EndpointHarnessIDs(), "Choose one of the registered harnesses.")
	}
	if in.Kind == "api" && in.Agent != "" && in.Agent != harnesspolicy.DirectAPIHarnessID {
		add("agent", "conflicting_kind_and_agent", "A direct API connection cannot specify a CLI agent.", nil, "Use harness: \"direct_api\" without agent, or omit kind: \"api\".")
	}

	// Protocol validation against modelproto + harness compatibility.
	var resolvedProto proto.ProtocolID
	if in.API != "" {
		drv, ok := modelproto.Resolve(in.API)
		if !ok {
			add("protocol", "unknown_protocol", fmt.Sprintf("Unknown protocol %q.", in.API), modelproto.IDStrings(), "Legacy aliases messages, responses, chat, genai are also accepted.")
		} else {
			resolvedProto = drv.ID()
			if harnessOK && !harnesspolicy.SupportsProtocol(desc.ID, resolvedProto) {
				// Older Web forms sent api:"messages" for every non-API launcher; only reject when explicitly mismatched
				// on direct_api, claude+responses, or chat on a launcher that lacks openai_chat.
				explicitMismatch := in.Protocol != "" || in.API == "chat" || in.API == "responses" || in.API == "genai" ||
					(desc.ID == "claude" && resolvedProto != proto.ProtocolAnthropicMessages) ||
					(desc.Kind == "direct_api" && !harnesspolicy.SupportsProtocol(desc.ID, resolvedProto))
				if explicitMismatch {
					add("protocol", "unsupported_protocol_for_harness",
						fmt.Sprintf("Harness %q does not support protocol %q.", desc.ID, resolvedProto),
						protocolIDStrings(desc.SupportedProtocols),
						fmt.Sprintf("Omit protocol to use %q, or pick a compatible harness.", desc.DefaultProtocol))
				}
			}
		}
	}

	if in.EndpointID != "" && endpointExists != nil && !endpointExists(in.EndpointID) {
		add("endpoint_id", "endpoint_not_found", fmt.Sprintf("Provider endpoint %q does not exist.", in.EndpointID), nil, "Run action \"list\" or \"endpoints\" to inspect available endpoint_id values.")
	}
	if in.BaseEndpoint != nil && strings.TrimSpace(in.BaseURL) != "" {
		p := resolvedProto
		if p == "" && harnessOK {
			p = harnesspolicy.DefaultProtocolOf(desc.ID, in.BaseEndpoint.BaseURL)
		}
		if modelproto.NormalizeBaseURL(string(p), in.BaseURL) != modelproto.NormalizeBaseURL(string(p), in.BaseEndpoint.BaseURLFor(p)) {
			add("base_url", "conflicting_endpoint_and_base_url",
				"base_url cannot be combined with endpoint_id; endpoint credentials are bound to the endpoint's own URL.",
				nil, "Omit base_url to reuse the endpoint's URL, or omit endpoint_id to create a new endpoint.")
		}
	}

	if in.Auth != "" && in.Auth != string(proto.AuthAPIKey) && in.Auth != string(proto.AuthBearer) {
		add("auth", "invalid_auth", "Unknown auth scheme.", []string{string(proto.AuthAPIKey), string(proto.AuthBearer)}, "")
	}
	if keyGiven(in.APIKey) && keyGiven(in.APIKeyReference) {
		add("api_key", "conflicting_credentials", "Provide either an API key or a secret reference, not both.", nil, "")
	}
	for m, ref := range in.MachineKeyReferences {
		if keyGiven(ref) && keyGiven(in.MachineKeys[m]) {
			add("machine_keys."+m, "conflicting_credentials", "Provide either a machine API key or a secret reference, not both.", nil, "")
		}
	}
	if harnessOK && !desc.SupportsCLIArgs && (len(in.Args) != 0 || in.SmallModel != "" || in.SubagentModel != "" || in.CustomModel != "") {
		add("args", "unsupported_for_harness", fmt.Sprintf("Harness %q does not accept CLI launch arguments or Claude-specific model slots.", desc.ID), nil, "")
	}
	for _, pair := range []struct{ field, value string }{
		{"subagent_model", in.SubagentModel},
		{"custom_model", in.CustomModel},
	} {
		if len(strings.TrimSpace(pair.value)) > 200 {
			add(pair.field, "too_long", pair.field+" must be at most 200 characters.", nil, "")
		}
	}
	if in.CustomModelName == "" && in.CustomModelDescription != "" {
		add("custom_model_name", "required_with_description", "custom_model_name is required when custom_model_description is set.", nil, "")
	}
	if in.DisplayName != nil {
		if d := strings.TrimSpace(*in.DisplayName); utf8.RuneCountInString(d) > MaxDisplayName || strings.IndexFunc(d, unicode.IsControl) >= 0 {
			add("display_name", "invalid_display_name", fmt.Sprintf("display_name must be at most %d printable characters.", MaxDisplayName), nil, "")
		}
	}
	needsURL := in.EndpointID == "" && (strings.TrimSpace(in.BaseURL) != "" || !harnessOK || desc.RequiresBaseURL)
	if needsURL || strings.TrimSpace(in.BaseURL) != "" {
		if err := CheckGateway(in.BaseURL); err != nil {
			add("base_url", "invalid_base_url", i18n.English(err), nil, "Use an http(s)://host[:port][/path] URL without userinfo, query, or fragment.")
		}
	}

	// Context policies
	if err := contextpolicy.ValidateValues(in.ContextPolicy); err != nil {
		add("context_policy", "invalid_context_policy", i18n.English(err), nil, "")
	}
	if in.ModelContextPolicies != nil {
		for model, policy := range *in.ModelContextPolicies {
			if !proto.ValidModelID(model) {
				add("model_context_policies."+model, "invalid_model_id", "Invalid model ID in model_context_policies.", nil, "")
				continue
			}
			if err := contextpolicy.ValidateValues(&policy); err != nil {
				add("model_context_policies."+model, "invalid_context_policy", i18n.English(err), nil, "")
			}
		}
	}
	if in.ContextModels != nil {
		for model, capability := range *in.ContextModels {
			if !proto.ValidModelID(model) {
				add("context_models."+model, "invalid_model_id", "Invalid model ID in context_models.", nil, "")
				continue
			}
			if err := contextpolicy.ValidateCapability(capability); err != nil {
				add("context_models."+model, "invalid_context_capability", i18n.English(err), nil, "")
			}
		}
	}

	// Models and efforts
	effortsAllowed := harnesspolicy.EffortVocabOf(in.Kind, in.Agent)
	checkEffortField := func(field, effort string) {
		if effort == "" {
			return
		}
		if harnessOK && desc.Kind == "direct_api" {
			if slices.Contains(effortsAllowed, effort) {
				return
			}
		} else {
			cliID := "claude"
			if harnessOK {
				cliID = desc.ID
			}
			if modelcatalog.Accepts(cliID, nil, effort) {
				return
			}
		}
		add(field, "invalid_effort", fmt.Sprintf("Effort %q is not supported by harness %q.", effort, cmp.Or(desc.ID, "claude")), effortsAllowed, "")
	}

	if in.Models != nil {
		seen := map[string]bool{}
		for idx, m := range *in.Models {
			prefix := fmt.Sprintf("models[%d]", idx)
			id := strings.TrimSpace(m.ID)
			if id == "" {
				add(prefix+".id", "required", "Each model entry requires a non-empty id.", nil, "")
				continue
			}
			if seen[id] {
				add(prefix+".id", "duplicate_model", fmt.Sprintf("Model %q is listed more than once.", id), nil, "")
			}
			seen[id] = true
			if m.ContextWindow < 0 {
				add(prefix+".context_window", "out_of_range", "context_window must be non-negative.", nil, "")
			}
			if m.MaxOutputTokens < 0 {
				add(prefix+".max_output_tokens", "out_of_range", "max_output_tokens must be non-negative.", nil, "")
			}
			for _, e := range m.Efforts {
				if e == "" {
					add(prefix+".efforts", "empty_effort", fmt.Sprintf("Model %q contains an empty effort entry.", id), effortsAllowed, "")
					continue
				}
				checkEffortField(prefix+".efforts", e)
			}
			checkEffortField(prefix+".default_effort", m.DefaultEffort)
			if m.DefaultEffort != "" && len(m.Efforts) > 0 && !slices.Contains(m.Efforts, m.DefaultEffort) {
				add(prefix+".default_effort", "default_effort_unlisted", fmt.Sprintf("default_effort %q for model %q must be in its efforts list.", m.DefaultEffort, id), m.Efforts, "")
			}
		}
	}

	if in.Speed != nil && *in.Speed != "" {
		if !harnessOK || desc.Kind == "direct_api" || !slices.Contains(desc.StartSpeeds, *in.Speed) {
			add("speed", "unsupported_speed", fmt.Sprintf("Speed %q is not supported by harness %q.", *in.Speed, cmp.Or(desc.ID, "claude")), desc.StartSpeeds, "")
		}
	}
	if in.Effort != nil {
		checkEffortField("effort", *in.Effort)
	}
	for _, num := range []struct {
		field string
		val   *int
	}{
		{"timeout_ms", in.TimeoutMS},
		{"compact_window", in.CompactWindow},
		{"max_context", in.MaxContext},
	} {
		if num.val != nil && *num.val < 0 {
			add(num.field, "out_of_range", num.field+" must be non-negative.", nil, "")
		}
	}
	if in.Proxy != nil && strings.TrimSpace(*in.Proxy) != "" {
		u, err := url.Parse(strings.TrimSpace(*in.Proxy))
		if err != nil || u.Host == "" || !slices.Contains([]string{"http", "https", "socks5", "socks5h"}, u.Scheme) {
			add("proxy", "invalid_proxy", "proxy must be an http, https, socks5, or socks5h URL with a host.", nil, "")
		} else if u.User != nil {
			add("proxy", "proxy_credentials_forbidden", "proxy URL must not embed credentials.", nil, "")
		}
	}
	if in.Headers != nil {
		if err := CheckHeaders(*in.Headers); err != nil {
			add("headers", "invalid_headers", i18n.English(err), nil, "Use one \"Header-Name: value\" per line without reserved protocol headers.")
		} else if strings.TrimSpace(*in.Headers) != "" && harnessOK && !desc.SupportsCustomHeaders {
			add("headers", "headers_unsupported", fmt.Sprintf("Harness %q does not support custom request headers.", desc.ID), nil, "")
		}
	}
	if in.Env != nil {
		if err := CheckEnv(*in.Env); err != nil {
			add("env", "invalid_env", i18n.English(err), nil, "Use one NAME=value per line.")
		}
	}
	for _, tier := range []struct {
		field string
		val   *string
	}{
		{"opus_model", in.OpusModel},
		{"sonnet_model", in.SonnetModel},
		{"haiku_model", in.HaikuModel},
		{"fable_model", in.FableModel},
	} {
		if tier.val != nil && len(strings.TrimSpace(*tier.val)) > 200 {
			add(tier.field, "too_long", tier.field+" must be at most 200 characters.", nil, "")
		}
	}
	if in.CatalogOnly != nil && *in.CatalogOnly && harnessOK && !desc.SupportsCatalogOnly {
		add("catalog_only", "catalog_only_unsupported", fmt.Sprintf("Harness %q does not support catalog_only mode.", desc.ID), nil, "")
	}
	if strings.TrimSpace(in.Model) == "" {
		add("model", "required", "A default model ID is required.", nil, "")
	}
	for idx, a := range in.Args {
		if !strings.HasPrefix(a, "-") {
			add(fmt.Sprintf("args[%d]", idx), "invalid_arg", fmt.Sprintf("Launch argument %s must start with '-'.", strconv.Quote(a)), nil, "")
		}
	}
	if harnessOK && len(in.HarnessOptions) > 0 {
		issues = append(issues, harnesspolicy.ValidateHarnessOptions(desc.ID, in.HarnessOptions)...)
	}

	// Scope validation
	if in.Share != nil && !slices.Contains([]string{ShareAll, ShareSelected, ShareNone}, *in.Share) {
		add("share", "invalid_share", "Invalid share mode.", []string{ShareAll, ShareSelected, ShareNone}, "")
	}
	if in.Share != nil && *in.Share == ShareSelected && (in.ScopeMachines == nil || len(*in.ScopeMachines) == 0) {
		add("scope_machines", "scope_empty", "scope_machines must list at least one machine when share is \"selected\".", nil, "")
	}
	if in.Delivery != nil && *in.Delivery != proto.DeliveryOnDemand && *in.Delivery != proto.DeliveryPush {
		add("delivery", "invalid_delivery", "Invalid delivery mode.", []string{proto.DeliveryOnDemand, proto.DeliveryPush}, "")
	}
	if in.OwnService != nil && *in.OwnService != proto.OwnServiceSkip && *in.OwnService != proto.OwnServiceUse {
		add("own_service", "invalid_own_service", "Invalid own_service mode.", []string{proto.OwnServiceUse, proto.OwnServiceSkip}, "")
	}
	if knownMachine != nil {
		checkMachine := func(field, id string) {
			if !knownMachine(id) {
				add(field, "unknown_machine", fmt.Sprintf("Unknown machine ID %q.", id), nil, "")
			}
		}
		if in.ScopeMachines != nil {
			for idx, id := range *in.ScopeMachines {
				checkMachine(fmt.Sprintf("scope_machines[%d]", idx), id)
			}
		}
		for m := range in.MachineKeys {
			checkMachine("machine_keys."+m, m)
		}
		for m := range in.MachineKeyReferences {
			checkMachine("machine_key_references."+m, m)
		}
	}

	if len(issues) == 0 {
		return nil
	}
	return &proto.ValidationError{Code: "validation_failed", Issues: issues}
}
