package codex

import (
	"cmp"

	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// ThreadContextConfig returns the overrides for a single start or resume RPC.
func ThreadContextConfig(binding *proto.LaunchBinding, effort string) (map[string]any, error) {
	launch, err := harness.AppServerContext().Bind(binding)
	if err != nil {
		return nil, err
	}
	config := launch.Thread
	if effort != "" && effort != "auto" {
		if config == nil {
			config = make(map[string]any)
		}
		config["model_reasoning_effort"] = effort
	}
	return config, nil
}

// ContextSample pairs the native app-server's current input with its effective
// window. A version-pinned total-scope binding can also establish the regular
// trigger once the native window and resolved model agree with its metadata.
func ContextSample(row proto.Session, reading proto.ContextTelemetry) proto.NativeObservation {
	o := proto.NativeObservation{NativeModel: row.Model, Basis: contextpolicy.BasisTotal, UsedTokens: reading.UsedTokens,
		UsableWindowTokens: reading.ContextWindow, Evidence: "thread/tokenUsage/updated"}
	b := contextpolicy.Binding(row)
	if b == nil || b.Capability == nil || b.Capability.MeterBasis != contextpolicy.BasisTotal ||
		!proto.SameLauncherModel(row.Model, b.Model) || b.Capability.UsablePercent <= 0 ||
		b.Capability.AutoCompactPercent <= 0 || reading.ContextWindow <= 0 {
		return o
	}
	cap := b.Capability
	window := int64(cap.DefaultWindowTokens)
	if v := b.Policy.ContextWindowTokens; v != nil {
		window = int64(*v)
	}
	if window <= 0 || window*int64(cap.UsablePercent)/100 != reading.ContextWindow {
		return o
	}
	o.SelectedWindowTokens = window
	if v := b.Policy.AutoCompactTokens; v != nil {
		o.AutoCompactAtTokens = min(int64(*v), window*int64(cap.AutoCompactPercent)/100)
		enabled := true
		o.AutoCompactEnabled = &enabled
	}
	return o
}

// ContextEvents orders the native thread's usage and deduplicates the two
// app-server encodings of a compaction. It belongs under the thread lock.
type ContextEvents struct {
	total, boundaryTotal int64
	turn, item           string
	afterBoundary        bool
	threadBoundary       bool
}

func (e *ContextEvents) Accept(active, turn string, total, input int64) bool {
	if active == "" || turn != active || input < 0 || total < e.total || e.afterBoundary && total <= e.boundaryTotal {
		return false
	}
	e.total = total
	e.afterBoundary = false
	return true
}

func (e *ContextEvents) Boundary(active, turn, item string) bool {
	if active == "" || turn != "" && turn != active {
		return false
	}
	if e.turn == active {
		switch {
		case item != "" && item == e.item:
			return false
		case item == "" && e.item != "" && !e.threadBoundary:
			e.threadBoundary = true
			return false
		case e.afterBoundary && item == "":
			return false
		case e.threadBoundary && e.item == "":
			e.item = item
			return false
		}
	}
	e.turn, e.item, e.afterBoundary, e.boundaryTotal = active, item, true, e.total
	e.threadBoundary = item == ""
	return true
}

func (s *companionSession) noteContextBoundary(turn, item string) {
	if !s.contextEvents.Boundary(cmp.Or(s.turn, s.lastTurn), turn, item) {
		return
	}
	harness.ObserveContext(&s.row, harness.ContextPositionOf(s.row), proto.NativeObservation{
		CompactBoundary: &proto.ContextBoundary{Source: "thread.compacted"}})
}
