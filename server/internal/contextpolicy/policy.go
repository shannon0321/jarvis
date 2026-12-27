// Package contextpolicy resolves and validates a launch's context settings.
package contextpolicy

import (
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const (
	Unsupported    = "context_policy_unsupported"
	OutOfRange     = "context_policy_out_of_range"
	Unverified     = "context_policy_unverified"
	RequiresRebind = "context_policy_requires_rebind"
	StaleBinding   = "context_policy_stale_binding"

	BasisTotal           = "total"
	NativeDefault        = "native_default"
	DirectoryDefault     = "model_catalog"
	LauncherDefault      = "launcher"
	LauncherModelDefault = "launcher_model"
	TierDefault          = "tier"
	Override             = "call"
)

type Error struct {
	error
	code string
	data json.RawMessage
}

func (e *Error) Unwrap() error { return e.error }

func (e *Error) WireError() (string, json.RawMessage) { return e.code, e.data }

type detail struct {
	Field     string                      `json:"field,omitempty"`
	Requested *int                        `json:"requested,omitempty"`
	Range     *proto.ContextTokenRange    `json:"range,omitempty"`
	Choices   []proto.ContextWindowChoice `json:"choices,omitempty"`
	Source    string                      `json:"source,omitempty"`
	Reason    string                      `json:"reason,omitempty"`
}

func Refuse(code string) error { return refusal(code, detail{}) }

func refusal(code string, d detail) error {
	args := i18n.Args{"field": cmp.Or(d.Field, "context_policy")}
	var m error
	switch code {
	case Unsupported:
		m = i18n.ErrEnglish("context-policy.context_policy_unsupported", args)
	case OutOfRange:
		m = i18n.ErrEnglish("context-policy.context_policy_out_of_range", args)
	case Unverified:
		m = i18n.ErrEnglish("context-policy.context_policy_unverified", args)
	case RequiresRebind:
		m = i18n.ErrEnglish("context-policy.context_policy_requires_rebind")
	case StaleBinding:
		m = i18n.ErrEnglish("context-policy.context_policy_stale_binding")
	}
	data, _ := json.Marshal(d)
	return &Error{error: m, code: code, data: data}
}

type Layer struct {
	Policy *proto.ContextPolicy
	Source string
}

// Inherit takes the first specified value of each field. A zero value is still a request.
func Inherit(layers ...Layer) (p proto.ContextPolicy, window, compact string) {
	window, compact = NativeDefault, NativeDefault
	for _, layer := range layers {
		if layer.Policy == nil {
			continue
		}
		if p.ContextWindowTokens == nil && layer.Policy.ContextWindowTokens != nil {
			p.ContextWindowTokens, window = layer.Policy.ContextWindowTokens, layer.Source
		}
		if p.AutoCompactTokens == nil && layer.Policy.AutoCompactTokens != nil {
			p.AutoCompactTokens, compact = layer.Policy.AutoCompactTokens, layer.Source
		}
	}
	return
}

func Empty(p *proto.ContextPolicy) bool {
	return p == nil || p.ContextWindowTokens == nil && p.AutoCompactTokens == nil
}

func Equal(a, b *proto.LaunchBinding) bool {
	if a == nil || b == nil {
		return a == b
	}
	return a.Fingerprint == b.Fingerprint
}

// Decode validates policy input from tool calls and settings.
func Decode(raw json.RawMessage) (*proto.ContextPolicy, error) {
	return decode(raw, jsonv2.RejectUnknownMembers(true))
}

func decode(raw json.RawMessage, opts ...jsonv2.Options) (*proto.ContextPolicy, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var p *proto.ContextPolicy
	if err := jsonv2.Unmarshal(raw, &p, opts...); err != nil {
		if value, ok := errors.AsType[*jsonv2.SemanticError](err); ok {
			code := OutOfRange
			if value.Err == jsonv2.ErrUnknownName {
				code = Unsupported
			}
			return nil, refusal(code, detail{Field: value.JSONPointer.LastToken()})
		}
		return nil, Refuse(OutOfRange)
	}
	return p, ValidateValues(p)
}

func VerifyRequest(raw json.RawMessage, binding *proto.LaunchBinding) error {
	// Node RPC accepts unknown members from other versions of the Manager.
	policy, err := decode(raw, json.DefaultOptionsV1(), json.ReportErrorsWithLegacySemantics(false))
	if err != nil || Empty(policy) {
		return err
	}
	if binding == nil {
		return Refuse(Unverified)
	}
	if !policy.Equal(&binding.Policy) {
		return Refuse(StaleBinding)
	}
	return nil
}

func ErrorDetails(err error) (string, json.RawMessage) {
	var coded interface {
		WireError() (string, json.RawMessage)
	}
	if errors.As(err, &coded) {
		code, data := coded.WireError()
		if strings.HasPrefix(code, "context_policy_") {
			return code, data
		}
	}
	return "", nil
}

// RefusalResult reports the same code and field information at the tool boundary.
func RefusalResult(err error) (proto.ToolResult, bool) {
	code, details := ErrorDetails(err)
	if code == "" {
		return proto.ToolResult{}, false
	}
	result := proto.TextResult(i18n.English(err), true)
	result.StructuredContent, _ = json.Marshal(struct {
		Code    string          `json:"code"`
		Details json.RawMessage `json:"details"`
	}{code, details})
	return result, true
}

func ValidateValues(p *proto.ContextPolicy) error {
	if p == nil {
		return nil
	}
	if w := p.ContextWindowTokens; w != nil && *w <= 0 {
		return refusal(OutOfRange, detail{Field: "context_window_tokens", Requested: w})
	}
	if t := p.AutoCompactTokens; t != nil && *t <= 0 {
		return refusal(OutOfRange, detail{Field: "auto_compact_tokens", Requested: t})
	}
	return nil
}

// LegacyContext records the launcher fields in their original units and scope.
// The adapter's legacy start still applies them; neither is a ContextPolicy default.
func LegacyContext(l proto.ManagedLauncher) *proto.LegacyLaunchContext {
	if l.MaxContext == 0 && l.CompactWindow == 0 {
		return nil
	}
	return &proto.LegacyLaunchContext{Version: "managed_launcher_v1", MaxContext: l.MaxContext, CompactWindow: l.CompactWindow}
}

// Bind validates the resolved request against the exact model/effort capability.
func Bind(launcher, model, effort, revision string, cap *proto.ModelContextCapability, legacy *proto.LegacyLaunchContext, layers ...Layer) (*proto.LaunchBinding, error) {
	if cap != nil {
		layers = append(layers, Layer{cap.Defaults, DirectoryDefault})
	}
	p, windowSource, compactSource := Inherit(layers...)
	if Empty(&p) && (legacy == nil || model == "" || revision == "") {
		return nil, nil
	}
	b := &proto.LaunchBinding{CatalogFingerprint: revision, Launcher: launcher, Model: model, Effort: effort, Policy: p,
		WindowSource: windowSource, AutoCompactSource: compactSource, Capability: cap, LegacyContext: legacy}
	if !Empty(&p) {
		if err := validate(b); err != nil {
			return nil, err
		}
	}
	b.Fingerprint = fingerprint(*b)
	return b, nil
}

func fingerprint(b proto.LaunchBinding) string {
	b.Fingerprint = ""
	bytes, _ := json.Marshal(b)
	hash := sha256.Sum256(bytes)
	return hex.EncodeToString(hash[:])
}

// Verify rechecks the supplied selection against the current node catalog.
func Verify(b *proto.LaunchBinding, launcher, model, effort, revision string, cap *proto.ModelContextCapability, legacy *proto.LegacyLaunchContext) error {
	if b.CatalogFingerprint != revision || b.Launcher != launcher || b.Model != model || b.Effort != effort {
		return Refuse(StaleBinding)
	}
	check := *b
	check.Capability, check.WindowChoice = cap, nil
	if b.LegacyContext != nil {
		check.LegacyContext = legacy
	}
	if Empty(&check.Policy) {
		if check.LegacyContext == nil {
			return Refuse(StaleBinding)
		}
	} else {
		if err := validate(&check); err != nil {
			return err
		}
	}
	if b.Fingerprint != fingerprint(check) || b.Fingerprint != fingerprint(*b) {
		return Refuse(StaleBinding)
	}
	return nil
}

// ValidateCapability checks the shape of a declared capability before it enters a catalog.
func ValidateCapability(cap proto.ModelContextCapability) error {
	if err := ValidateValues(cap.Defaults); err != nil {
		return err
	}
	for _, bounds := range []*proto.ContextTokenRange{cap.Window, cap.AutoCompact} {
		if bounds != nil && (bounds.Min <= 0 || bounds.Max < bounds.Min || bounds.Step < 0) {
			return Refuse(OutOfRange)
		}
	}
	for _, choice := range cap.Windows {
		if choice.Tokens <= 0 || choice.UsableTokens < 0 || choice.UsableTokens > choice.Tokens {
			return Refuse(OutOfRange)
		}
	}
	if cap.DefaultWindowTokens < 0 || cap.UsablePercent < 0 || cap.UsablePercent > 100 ||
		cap.AutoCompactPercent < 0 || cap.AutoCompactPercent > 100 || cap.CompactWindowOffset < 0 {
		return Refuse(OutOfRange)
	}
	return nil
}

func validate(b *proto.LaunchBinding) error {
	p, cap := b.Policy, b.Capability
	if err := ValidateValues(&p); err != nil {
		return err
	}
	var w, t detail
	w.Field, w.Requested, w.Source = "context_window_tokens", p.ContextWindowTokens, b.WindowSource
	t.Field, t.Requested, t.Source = "auto_compact_tokens", p.AutoCompactTokens, b.AutoCompactSource
	first := w
	if w.Requested == nil {
		first = t
	}
	if cap == nil {
		return refusal(Unverified, first)
	}
	w.Range, w.Choices, w.Reason = cap.Window, cap.Windows, cap.Reason
	t.Range, t.Reason = cap.AutoCompact, cap.Reason
	first = w
	if w.Requested == nil {
		first = t
	}
	if cap.Reason == Unsupported {
		return refusal(Unsupported, first)
	}
	if cap.Contract == "" || cap.Version == "" || cap.Evidence == "" || b.CatalogFingerprint == "" ||
		len(cap.Efforts) != 0 && !slices.Contains(cap.Efforts, b.Effort) {
		return refusal(Unverified, first)
	}

	window, usable := cap.DefaultWindowTokens, 0
	if w.Requested != nil {
		window = *w.Requested
		switch {
		case len(cap.Windows) != 0:
			i := slices.IndexFunc(cap.Windows, func(c proto.ContextWindowChoice) bool { return c.Tokens == window })
			if i < 0 {
				return refusal(OutOfRange, w)
			}
			choice := cap.Windows[i]
			b.WindowChoice, usable = &choice, choice.UsableTokens
		case cap.Window == nil:
			return refusal(Unsupported, w)
		case !inRange(window, cap.Window):
			return refusal(OutOfRange, w)
		}
	}
	if t.Requested == nil {
		return nil
	}
	if cap.AutoCompact == nil || cap.MeterBasis != BasisTotal {
		return refusal(Unsupported, t)
	}
	if usable == 0 && window > 0 {
		usable = percent(window, cmp.Or(cap.UsablePercent, 100))
	}
	if usable <= 0 {
		return refusal(Unverified, t)
	}
	ceiling := usable
	if cap.AutoCompactPercent > 0 {
		ceiling = min(ceiling, percent(window, cap.AutoCompactPercent))
	}
	if cap.CompactWindowOffset > 0 {
		ceiling = min(ceiling, window-cap.CompactWindowOffset)
	}
	bounds := *cap.AutoCompact
	bounds.Max = min(bounds.Max, ceiling)
	t.Range = &bounds
	if !inRange(*t.Requested, &bounds) {
		return refusal(OutOfRange, t)
	}
	return nil
}

func MatchesModel(row proto.AgentModel, model string) bool {
	if model == "" {
		return false
	}
	if model == row.ID || model == row.Resolved || slices.Contains(row.Aliases, model) {
		return true
	}
	for _, variant := range row.Variants {
		if variant == model {
			return true
		}
	}
	return false
}

func inRange(v int, r *proto.ContextTokenRange) bool {
	return v >= r.Min && v <= r.Max && (r.Step <= 1 || (v-r.Min)%r.Step == 0)
}

func percent(v, p int) int {
	return v/100*p + v%100*p/100
}
