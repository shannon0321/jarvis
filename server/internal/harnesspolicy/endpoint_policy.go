package harnesspolicy

import (
	"cmp"
	"net/url"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// DirectAPIHarnessID identifies the manager-direct HTTP API target (no local CLI process).
const DirectAPIHarnessID = "direct_api"

// EndpointSupport declares the custom-endpoint, protocol, authentication, and typed option capabilities of an Engine
// or direct-API target. Server validation, persona_settings describe, and the Web UI read directly from this registry.
type EndpointSupport struct {
	DisplayName            string
	Kind                   string // "cli" | "direct_api"
	SupportedProtocols     []proto.ProtocolID
	DefaultProtocol        proto.ProtocolID
	AuthSchemes            []proto.AuthScheme
	DefaultAuth            proto.AuthScheme
	EffortVocab            []string
	SupportsCustomEndpoint bool
	RequiresBaseURL        bool
	SupportsCustomHeaders  bool
	SupportsProxy          bool
	SupportsCatalogOnly    bool
	SupportsOwnService     bool
	SupportsModelProbe     bool
	SupportsCLIArgs        bool
	DefaultOwnService      string
	OptionFields           []proto.OptionFieldSpec
	URLHintKey             string
	// ProtocolForURL optionally overrides DefaultProtocol based on the gateway host (e.g. official Google AI host).
	ProtocolForURL func(baseURL string) proto.ProtocolID
}

// Descriptor projects e's EndpointSupport and engine capabilities into the wire HarnessDescriptor contract.
func (e Engine) Descriptor() proto.HarnessDescriptor {
	efforts := e.Endpoint.EffortVocab
	if len(efforts) == 0 {
		efforts = e.EffortLevels()
	} else {
		efforts = slices.Clone(efforts)
	}
	kind := cmp.Or(e.Endpoint.Kind, "cli")
	defaultOwn := cmp.Or(e.Endpoint.DefaultOwnService, proto.OwnServiceUse)
	return proto.HarnessDescriptor{
		ID:                     e.ID,
		DisplayName:            cmp.Or(e.Endpoint.DisplayName, e.ID),
		Kind:                   kind,
		SupportedProtocols:     slices.Clone(e.Endpoint.SupportedProtocols),
		DefaultProtocol:        e.Endpoint.DefaultProtocol,
		AuthSchemes:            slices.Clone(e.Endpoint.AuthSchemes),
		DefaultAuth:            e.Endpoint.DefaultAuth,
		EffortLevels:           efforts,
		StartSpeeds:            slices.Clone(e.StartSpeeds),
		SupportsCustomEndpoint: e.Endpoint.SupportsCustomEndpoint,
		RequiresBaseURL:        e.Endpoint.RequiresBaseURL,
		SupportsCustomHeaders:  e.Endpoint.SupportsCustomHeaders,
		SupportsProxy:          e.Endpoint.SupportsProxy,
		SupportsCatalogOnly:    e.Endpoint.SupportsCatalogOnly,
		SupportsOwnService:     e.Endpoint.SupportsOwnService,
		SupportsModelProbe:     e.Endpoint.SupportsModelProbe,
		SupportsCLIArgs:        e.Endpoint.SupportsCLIArgs,
		DefaultOwnService:      defaultOwn,
		OptionFields:           slices.Clone(e.Endpoint.OptionFields),
		URLHintKey:             e.Endpoint.URLHintKey,
	}
}

// endpointTargets holds every registered endpoint-capable target in declaration order: native CLI engines followed
// by non-CLI targets such as direct_api.
var endpointTargets []Engine

// Descriptors returns the complete ordered list of HarnessDescriptors (CLIs + direct_api).
func Descriptors() []proto.HarnessDescriptor {
	out := make([]proto.HarnessDescriptor, 0, len(endpointTargets))
	for _, t := range endpointTargets {
		out = append(out, t.Descriptor())
	}
	return out
}

// DescriptorOf returns the HarnessDescriptor registered for id ("claude", "codex", "agy", "direct_api", ...).
// The legacy alias "api" resolves to DirectAPIHarnessID.
func DescriptorOf(id string) (proto.HarnessDescriptor, bool) {
	t, ok := targetOf(id)
	if !ok {
		return proto.HarnessDescriptor{}, false
	}
	return t.Descriptor(), true
}

func targetOf(id string) (Engine, bool) {
	norm := strings.ToLower(strings.TrimSpace(id))
	if norm == "api" {
		norm = DirectAPIHarnessID
	}
	for _, t := range endpointTargets {
		if t.ID == norm {
			return t, true
		}
	}
	return Engine{}, false
}

// ResolveHarness resolves a legacy (kind, agent) pair or explicit harness ID to its canonical HarnessDescriptor.
// Empty kind and empty agent resolve to the unnamed default engine (claude).
func ResolveHarness(kind, agent string) (proto.HarnessDescriptor, bool) {
	k := strings.ToLower(strings.TrimSpace(kind))
	a := strings.ToLower(strings.TrimSpace(agent))
	if k == "api" || k == DirectAPIHarnessID || a == DirectAPIHarnessID {
		return DescriptorOf(DirectAPIHarnessID)
	}
	if a == "" {
		u, ok := UnnamedEngine()
		if !ok {
			return proto.HarnessDescriptor{}, false
		}
		a = u.ID
	}
	return DescriptorOf(a)
}

// EndpointHarnessIDs lists every valid harness ID accepted by endpoint bindings in declaration order.
func EndpointHarnessIDs() []string {
	out := make([]string, 0, len(endpointTargets))
	for _, t := range endpointTargets {
		out = append(out, t.ID)
	}
	return out
}

// DisplayNameOf returns the human-facing display name for a harness ID, falling back to the unnamed engine's name
// for empty IDs or the raw ID for unknown runtimes.
func DisplayNameOf(id string) string {
	if strings.TrimSpace(id) == "" {
		if u, ok := UnnamedEngine(); ok {
			return cmp.Or(u.Endpoint.DisplayName, u.ID)
		}
	}
	if t, ok := targetOf(id); ok {
		return cmp.Or(t.Endpoint.DisplayName, t.ID)
	}
	return id
}

// SupportsProtocol reports whether harnessID natively supports protocol p.
func SupportsProtocol(harnessID string, p proto.ProtocolID) bool {
	t, ok := targetOf(harnessID)
	if !ok {
		return false
	}
	return slices.Contains(t.Endpoint.SupportedProtocols, proto.NormalizeProtocolID(string(p)))
}

// DefaultProtocolOf infers the canonical ProtocolID for harnessID given baseURL.
func DefaultProtocolOf(harnessID, baseURL string) proto.ProtocolID {
	t, ok := targetOf(harnessID)
	if !ok {
		return ""
	}
	if t.Endpoint.ProtocolForURL != nil && strings.TrimSpace(baseURL) != "" {
		if p := t.Endpoint.ProtocolForURL(baseURL); p != "" {
			return p
		}
	}
	return t.Endpoint.DefaultProtocol
}

// EffortVocabOf returns the thinking-level vocabulary accepted for a (kind, agent) provider.
func EffortVocabOf(kind, agent string) []string {
	if d, ok := ResolveHarness(kind, agent); ok && len(d.EffortLevels) > 0 {
		return slices.Clone(d.EffortLevels)
	}
	return slices.Clone(proto.EffortLevels)
}

// ValidateHarnessOptions checks opts against the OptionFields schema registered on harnessID.
func ValidateHarnessOptions(harnessID string, opts map[string]any) []proto.ValidationIssue {
	if len(opts) == 0 {
		return nil
	}
	d, ok := DescriptorOf(harnessID)
	if !ok {
		return []proto.ValidationIssue{{
			Field:         "harness",
			Code:          "unknown_harness",
			Message:       "Unknown harness " + harnessID + ".",
			AllowedValues: EndpointHarnessIDs(),
		}}
	}
	allowed := make(map[string]proto.OptionFieldSpec, len(d.OptionFields))
	allowedNames := make([]string, 0, len(d.OptionFields))
	for _, f := range d.OptionFields {
		allowed[f.Key] = f
		allowedNames = append(allowedNames, f.Key)
	}
	keys := make([]string, 0, len(opts))
	for k := range opts {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var issues []proto.ValidationIssue
	for _, k := range keys {
		spec, known := allowed[k]
		if !known {
			issues = append(issues, proto.ValidationIssue{
				Field:         "harness_options." + k,
				Code:          "unknown_harness_option",
				Message:       "Option " + k + " is not supported by harness " + d.ID + ".",
				AllowedValues: allowedNames,
			})
			continue
		}
		v := opts[k]
		if v == nil {
			continue
		}
		switch spec.Type {
		case "string":
			if _, ok := v.(string); !ok {
				issues = append(issues, proto.ValidationIssue{
					Field:   "harness_options." + k,
					Code:    "invalid_type",
					Message: "Option " + k + " must be a string.",
				})
			}
		case "enum":
			s, ok := v.(string)
			if !ok || (s != "" && !slices.Contains(spec.Enum, s)) {
				issues = append(issues, proto.ValidationIssue{
					Field:         "harness_options." + k,
					Code:          "invalid_enum",
					Message:       "Option " + k + " has an unsupported value.",
					AllowedValues: slices.Clone(spec.Enum),
				})
			}
		case "bool":
			if _, ok := v.(bool); !ok {
				issues = append(issues, proto.ValidationIssue{
					Field:   "harness_options." + k,
					Code:    "invalid_type",
					Message: "Option " + k + " must be a boolean.",
				})
			}
		case "int":
			switch n := v.(type) {
			case int:
				if n < 0 {
					issues = append(issues, proto.ValidationIssue{Field: "harness_options." + k, Code: "out_of_range", Message: "Option " + k + " must be non-negative."})
				}
			case float64:
				if n < 0 || float64(int(n)) != n {
					issues = append(issues, proto.ValidationIssue{Field: "harness_options." + k, Code: "invalid_type", Message: "Option " + k + " must be a non-negative integer."})
				}
			default:
				issues = append(issues, proto.ValidationIssue{Field: "harness_options." + k, Code: "invalid_type", Message: "Option " + k + " must be a non-negative integer."})
			}
		}
	}
	return issues
}

func isGoogleAIHost(raw string) bool {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return false
	}
	h := strings.ToLower(u.Hostname())
	return h == "generativelanguage.googleapis.com" || strings.HasSuffix(h, ".aiplatform.googleapis.com") || h == "aiplatform.googleapis.com"
}
