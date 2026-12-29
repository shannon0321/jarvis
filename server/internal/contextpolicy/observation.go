package contextpolicy

import (
	"cmp"

	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const (
	AwaitingConfirmation = "awaiting_confirmation"
	Effective            = "effective"
	Mismatch             = "mismatch"
	RegularCompaction    = "regular_compaction"
	WindowCapacity       = "window_capacity"
	MainRollover         = "main_rollover"
	BasisNativeUsage     = "native_usage"
	BasisExportedInput   = "exported_input"
)

// Native returns the observation for the row's currently pinned binding.
func Native(row proto.Session) *proto.NativeObservation {
	if row.Facets == nil {
		return nil
	}
	return row.Facets.NativeContext
}

func Binding(row proto.Session) *proto.LaunchBinding {
	if row.Facets == nil {
		return nil
	}
	return row.Facets.ContextBinding
}

type NativeIdentity struct {
	Thread, Generation, Binding string
}

func Identity(o *proto.NativeObservation) NativeIdentity {
	if o == nil {
		return NativeIdentity{}
	}
	return NativeIdentity{o.NativeThread, o.Generation, o.BindingFingerprint}
}

// ConfirmedLimit interprets a native limit in the occupation's own basis.
func ConfirmedLimit(o proto.NativeObservation) (int64, string) {
	if o.Basis != BasisTotal || o.UsableWindowTokens <= 0 {
		return 0, ""
	}
	if o.AutoCompactEnabled != nil && !*o.AutoCompactEnabled {
		return o.UsableWindowTokens, WindowCapacity
	}
	if o.AutoCompactAtTokens > 0 {
		return min(o.UsableWindowTokens, o.AutoCompactAtTokens), RegularCompaction
	}
	return 0, ""
}

// Project pairs the active native counter with a compatible trigger or window.
func Project(row proto.Session) proto.ContextTelemetry {
	var t proto.ContextTelemetry
	if row.Facets != nil && row.Facets.ContextTelemetry != nil {
		t = *row.Facets.ContextTelemetry
	}
	o, b := Native(row), Binding(row)
	t.State, t.UsedTokens, t.LimitTokens = AwaitingConfirmation, nil, 0
	t.ContextWindow, t.CompactThresholdTokens, t.LimitKind, t.Basis = 0, 0, "", ""
	t.UsableWindowTokens, t.AutoCompactAtTokens, t.CompactBoundary = 0, 0, nil
	if o == nil || o.Generation == "" || o.NativeThread == "" ||
		(b != nil && b.Fingerprint != o.BindingFingerprint) || (b == nil && o.BindingFingerprint != "") {
		return t
	}
	t.Basis, t.UsedTokens = o.Basis, o.UsedTokens
	t.UsableWindowTokens, t.AutoCompactAtTokens = o.UsableWindowTokens, o.AutoCompactAtTokens
	// The declared window is visible while the usable limit and occupation are still unknown.
	t.ContextWindow = cmp.Or(o.UsableWindowTokens, o.NominalWindowTokens)
	t.CompactThresholdTokens = o.AutoCompactAtTokens
	t.CompactBoundary = o.CompactBoundary
	t.LimitTokens, t.LimitKind = ConfirmedLimit(*o)
	confirmed := t.LimitTokens > 0
	if !confirmed && t.UsableWindowTokens > 0 {
		t.LimitTokens, t.LimitKind = t.UsableWindowTokens, WindowCapacity
	}
	if t.LimitTokens > 0 && t.UsedTokens != nil {
		switch o.Basis {
		case BasisTotal, BasisNativeUsage, BasisExportedInput:
			t.State = Effective
		}
	}
	if b != nil {
		p := b.Policy
		switch {
		case windowMismatch(b, o):
			t.State = Mismatch
		case p.AutoCompactTokens != nil && (o.AutoCompactEnabled != nil && !*o.AutoCompactEnabled ||
			o.AutoCompactAtTokens > 0 && o.AutoCompactAtTokens != int64(*p.AutoCompactTokens)):
			t.State = Mismatch
		case !confirmed && (p.AutoCompactTokens != nil || p.ContextWindowTokens != nil && o.SelectedWindowTokens == 0):
			t.State = AwaitingConfirmation
		}
	}
	return t
}

func windowMismatch(b *proto.LaunchBinding, o *proto.NativeObservation) bool {
	window := b.Policy.ContextWindowTokens
	if window == nil {
		return false
	}
	if o.SelectedWindowTokens > 0 {
		return o.SelectedWindowTokens != int64(*window)
	}
	return b.Capability != nil && b.Capability.UsablePercent > 0 && o.UsableWindowTokens > 0 &&
		int64(percent(*window, b.Capability.UsablePercent)) != o.UsableWindowTokens
}

// Report describes a writable scope and the evidence and values available for it.
type Report struct {
	Scope             string                        `json:"scope"`
	Requested         proto.ContextPolicy           `json:"requested"`
	WindowSource      string                        `json:"window_source"`
	AutoCompactSource string                        `json:"auto_compact_source"`
	Capability        *proto.ModelContextCapability `json:"capability,omitempty"`
	Effective         *proto.NativeObservation      `json:"effective,omitempty"`
	Binding           *proto.LaunchBinding          `json:"binding,omitempty"`
	State             string                        `json:"state"`
	Reason            string                        `json:"reason,omitempty"`
}

func Describe(scope string, policy proto.ContextPolicy, binding *proto.LaunchBinding, sample *proto.NativeObservation, capability *proto.ModelContextCapability) Report {
	_, window, compact := Inherit(Layer{Policy: &policy, Source: scope})
	r := Report{Scope: scope, Requested: policy, WindowSource: window, AutoCompactSource: compact,
		Capability: capability, Binding: binding, State: AwaitingConfirmation}
	switch {
	case capability == nil:
		r.Reason = Unverified
	case capability.Reason != "":
		r.Reason = capability.Reason
	case capability.Evidence == "":
		r.Reason = Unverified
	}
	if binding != nil {
		r.WindowSource, r.AutoCompactSource = binding.WindowSource, binding.AutoCompactSource
	}
	if sample != nil && sample.Evidence != "" {
		row := proto.Session{Facets: &proto.SessionFacets{ContextBinding: binding, NativeContext: sample}}
		r.State = Project(row).State
		if r.State == Effective && binding != nil && binding.Policy.ContextWindowTokens != nil && sample.SelectedWindowTokens == 0 {
			r.State = AwaitingConfirmation // the usage has its limit; the window asked for is not named yet
		}
		r.Effective = sample
	}
	return r
}

func Usage(row proto.Session) (used, limit int) {
	if Native(row) == nil && Binding(row) == nil {
		return harnesspolicy.LegacyContextUsage(row)
	}
	t := Project(row)
	if t.UsedTokens != nil {
		used = int(*t.UsedTokens)
	}
	if t.State == Effective {
		limit = int(t.LimitTokens)
	}
	return used, limit
}
