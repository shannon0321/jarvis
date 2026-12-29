package harness

import (
	"strconv"

	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/shellcmd"
)

// ContextHooks describes the adapter's registered native destinations. Catalogs
// select the contract and express its ranges without supplying executable keys.
type ContextHooks struct {
	Contract      string
	CompactArg    string
	CompactEnv    string
	ThreadWindow  string
	ThreadCompact string
	HostWindow    bool
}

func MessagesContext() ContextHooks {
	return ContextHooks{Contract: "messages_context_v1", CompactArg: "--autocompact", CompactEnv: "CLAUDE_CODE_AUTO_COMPACT_WINDOW"}
}

func AppServerContext() ContextHooks {
	return ContextHooks{Contract: "thread_context_v1", ThreadWindow: "model_context_window", ThreadCompact: "model_auto_compact_token_limit"}
}

func ACPContext() ContextHooks {
	return ContextHooks{Contract: "acp_context_v1", CompactEnv: "AGY_CLI_AUTO_COMPACT_OVERRIDE", HostWindow: true}
}

// CallerEnvironment applies the same compact value the adapter put in argv
// after a managed wrapper has built its provider environment. The native
// environment takes precedence over argv.
func (h ContextHooks) CallerEnvironment(args, env []string) []string {
	if compact := shellcmd.LastFlagValue(args, h.CompactArg); compact != "" {
		return identity.Environment(env, h.CompactEnv+"="+compact)
	}
	return env
}

func (h ContextHooks) supports(cap proto.ModelContextCapability) bool {
	if h.Contract == "" || h.Contract != cap.Contract {
		return false
	}
	if cap.AutoCompact != nil && h.ThreadCompact == "" && h.CompactEnv == "" {
		return false
	}
	if h.ThreadWindow != "" {
		return true
	}
	if cap.Window != nil && len(cap.Windows) == 0 {
		return false
	}
	for _, choice := range cap.Windows {
		if h.HostWindow {
			switch choice.NativeSetting {
			case "256K", "512K", "900K":
			default:
				return false
			}
		} else if !proto.ValidModelID(choice.NativeModel) || choice.NativeModel == "" {
			return false
		}
	}
	return true
}

// ContextLaunch contains the typed output of the launch binding.
type ContextLaunch struct {
	Model  string
	Argv   []string
	Env    []string
	Thread map[string]any
	Preset string
}

func (h ContextHooks) Bind(b *proto.LaunchBinding) (ContextLaunch, error) {
	var out ContextLaunch
	if b == nil || contextpolicy.Empty(&b.Policy) {
		return out, nil
	}
	if b.Capability == nil || !h.supports(*b.Capability) {
		return out, contextpolicy.Refuse(contextpolicy.Unsupported)
	}
	if w := b.Policy.ContextWindowTokens; w != nil {
		switch {
		case h.ThreadWindow != "":
			out.Thread = map[string]any{h.ThreadWindow: *w}
		case h.HostWindow && b.WindowChoice != nil:
			out.Preset = b.WindowChoice.NativeSetting
		case b.WindowChoice != nil:
			out.Model = b.WindowChoice.NativeModel
		default:
			return out, contextpolicy.Refuse(contextpolicy.Unsupported)
		}
	}
	if t := b.Policy.AutoCompactTokens; t != nil {
		if h.ThreadCompact != "" {
			if out.Thread == nil {
				out.Thread = make(map[string]any)
			}
			out.Thread[h.ThreadCompact] = *t
		} else {
			nominal := strconv.FormatInt(int64(*t)+int64(b.Capability.CompactWindowOffset), 10)
			out.Env = []string{h.CompactEnv + "=" + nominal}
			if h.CompactArg != "" {
				out.Argv = []string{h.CompactArg, nominal}
			}
		}
	}
	return out, nil
}

func (b Bridge) BindContext(binding *proto.LaunchBinding) (ContextLaunch, error) {
	return b.hooks.Context.Bind(binding)
}

func (b Bridge) SupportsContext(capability proto.ModelContextCapability) bool {
	return b.hooks.Context.supports(capability)
}

// StartContext opens a new generation on the row under the native session lock.
func StartContext(row *proto.Session, nativeThread string, binding *proto.LaunchBinding) {
	StartContextGeneration(row, nativeThread, identity.NewUUID(), binding)
}

// StartContextGeneration loads the identity of an already opened native connection.
func StartContextGeneration(row *proto.Session, nativeThread, generation string, binding *proto.LaunchBinding) {
	next := proto.NativeObservation{NativeThread: nativeThread, Generation: generation}
	if binding != nil {
		next.BindingFingerprint = binding.Fingerprint
	}
	updateContext(row, func(f *proto.SessionFacets) {
		f.ContextBinding, f.NativeContext = binding, &next
	})
}

// DeclareContextWindow records the launcher's window before native usage arrives.
// A declaration alone cannot confirm a policy or drive compaction.
func DeclareContextWindow(row *proto.Session, window int) {
	if window > 0 {
		ObserveContext(row, ContextPositionOf(*row), proto.NativeObservation{NominalWindowTokens: int64(window)})
	}
}

// SwitchContextModel leaves the reading to the model just chosen: the count of the conversation stays, and what was
// confirmed before goes. asked: the adapter has asked for the new limits, so the old ones stand until the answer.
func SwitchContextModel(row *proto.Session, asked bool) {
	prev := contextpolicy.Native(*row)
	if prev == nil {
		return
	}
	next := *prev
	next.Sequence++
	next.NativeModel, next.SelectedWindowTokens = "", 0
	if !asked {
		next.UsableWindowTokens, next.NominalWindowTokens, next.AutoCompactAtTokens, next.AutoCompactEnabled, next.PeakUsedTokens = 0, 0, 0, nil, 0
	}
	updateContext(row, func(f *proto.SessionFacets) { f.NativeContext = &next })
}

// ContextPosition is carried by reads that complete asynchronously.
type ContextPosition struct {
	Generation string
	Cycle      int
	Sequence   int
}

func ContextPositionOf(row proto.Session) ContextPosition {
	if row.Facets != nil && row.Facets.NativeContext != nil {
		o := row.Facets.NativeContext
		return ContextPosition{o.Generation, o.Cycle, o.Sequence}
	}
	return ContextPosition{}
}

// ObserveContext only applies an observation whose native position is still
// current. A boundary has no occupation until its own post-compaction count
// or a fresh sample arrives.
func ObserveContext(row *proto.Session, at ContextPosition, sample proto.NativeObservation) bool {
	cycles := 0
	if sample.CompactBoundary != nil {
		cycles = 1
	}
	return observeContext(row, at, sample, cycles)
}

// ObserveContextBoundaries admits a native export with an exact checkpoint count.
func ObserveContextBoundaries(row *proto.Session, at ContextPosition, cycles int, sample proto.NativeObservation) bool {
	return observeContext(row, at, sample, cycles)
}

func observeContext(row *proto.Session, at ContextPosition, sample proto.NativeObservation, cycles int) bool {
	if at.Generation == "" || ContextPositionOf(*row) != at {
		return false
	}
	prev := row.Facets.NativeContext
	next := *prev
	if sample.NativeModel != "" && prev.NativeModel != "" && sample.NativeModel != prev.NativeModel {
		next = proto.NativeObservation{
			NativeThread: prev.NativeThread, Generation: prev.Generation, BindingFingerprint: prev.BindingFingerprint,
			Cycle: prev.Cycle, Sequence: prev.Sequence,
		}
	}
	next.Sequence++
	if sample.NativeModel != "" {
		next.NativeModel = sample.NativeModel
	}
	if sample.Basis != "" && sample.Basis != next.Basis {
		next.Basis = sample.Basis
		next.PeakUsedTokens = 0
		next.UsedTokens, next.AutoCompactEnabled = nil, nil
		next.AutoCompactAtTokens = 0
	}
	if sample.CompactBoundary != nil {
		next.Cycle += cycles
		next.CompactBoundary = sample.CompactBoundary
		next.UsedTokens = sample.CompactBoundary.PostTokens
	}
	if sample.UsedTokens != nil {
		next.UsedTokens = sample.UsedTokens
	}
	if sample.Evidence != "" {
		next.Evidence = sample.Evidence
	}
	if sample.SelectedWindowTokens > 0 {
		next.SelectedWindowTokens = sample.SelectedWindowTokens
	}
	if sample.NominalWindowTokens > 0 {
		next.NominalWindowTokens = sample.NominalWindowTokens
	}
	if sample.UsableWindowTokens > 0 {
		if next.UsableWindowTokens != sample.UsableWindowTokens {
			next.AutoCompactAtTokens, next.AutoCompactEnabled = 0, nil
		}
		next.UsableWindowTokens = sample.UsableWindowTokens
	}
	if sample.AutoCompactAtTokens > 0 || sample.AutoCompactEnabled != nil {
		next.AutoCompactAtTokens, next.AutoCompactEnabled = sample.AutoCompactAtTokens, sample.AutoCompactEnabled
	}
	before, beforeKind := contextpolicy.ConfirmedLimit(*prev)
	limit, kind := contextpolicy.ConfirmedLimit(next)
	if limit != before || kind != beforeKind {
		next.PeakUsedTokens = 0
	}
	if limit > 0 {
		if sample.CompactBoundary != nil && sample.CompactBoundary.PreTokens != nil {
			next.PeakUsedTokens = max(next.PeakUsedTokens, *sample.CompactBoundary.PreTokens)
		}
		if next.UsedTokens != nil {
			next.PeakUsedTokens = max(next.PeakUsedTokens, *next.UsedTokens)
		}
	}
	updateContext(row, func(f *proto.SessionFacets) { f.NativeContext = &next })
	return true
}

func updateContext(row *proto.Session, apply func(*proto.SessionFacets)) {
	var next proto.SessionFacets
	if row.Facets != nil {
		next = *row.Facets
	}
	apply(&next)
	row.Facets = &next
}
