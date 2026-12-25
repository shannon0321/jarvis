package external

import (
	"cmp"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex/appserver"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Observation is the app-server's mutable view of an attached thread. The
// owner serializes events and snapshot commits for each connection.
type Observation struct {
	Ended, Partial, Failure, FailureKind string
	Files                                map[string][]string
	Overview                             appserver.Overview
	buffer                               *strings.Builder
	lastDelta                            time.Time
}

// ThreadView is the current turn and settings exposed to the session owner.
type ThreadView struct {
	Turn, Status               string
	Model, Effort, ServiceTier string
	ServiceTierRevision        uint64
}

type EventEffects struct {
	Delta                  string
	Emit, Refresh, Publish bool
}

// Observe applies the native notification before the caller publishes its effects.
func (t *Observation) Observe(ev appserver.Event, now time.Time, view *ThreadView) EventEffects {
	delta := ""
	emit := false
	refresh := false
	overviewChanged := t.Overview.Observe(ev, now.UTC())
	switch ev.Kind {
	case appserver.ThreadReverted:
		t.Partial, t.Failure, t.FailureKind = "", "", ""
		t.buffer = nil
		emit, refresh = true, true
	case appserver.TurnStarted:
		view.Turn = ev.Turn.ID
		view.Status = proto.StatusWorking
		t.Failure, t.FailureKind = "", ""
		t.Partial = ""
		t.buffer = nil
		emit = true
	case appserver.TurnCompleted:
		// A turn that began before Persona joined (a resume started with its message, #5598) never had its
		// turn/started here: with no turn known, this is its end, or its live text would stay on the hub.
		if view.Turn == ev.Turn.ID || (view.Turn == "" && ev.Turn.ID != t.Ended) {
			view.Turn = ""
			t.Ended = ev.Turn.ID
			view.Status = proto.StatusDone
			t.Failure, t.FailureKind = ev.Failure, ev.FailureKind
			t.Partial = ""
			t.buffer = nil
			emit = true
			refresh = true
		}
	case appserver.ItemStarted:
		if ev.Item.Type == "fileChange" {
			t.Files[ev.Item.ID] = ev.Item.Paths()
		}
		if ev.Item.Type == "agentMessage" {
			t.Partial = ""
			t.buffer = nil
			emit = true
			refresh = true
		}
	case appserver.AgentMessageDelta:
		if t.buffer == nil {
			t.buffer = &strings.Builder{}
		}
		t.buffer.WriteString(ev.Delta)
		t.Partial = t.buffer.String()
		delta = t.Partial
		emit = now.Sub(t.lastDelta) >= 80*time.Millisecond
		if emit {
			t.lastDelta = now
		}
	case appserver.ThreadSettings: // the thread's settings changed: on the computer, or from here (codex_effort.go)
		view.Model, view.Effort = cmp.Or(ev.Settings.Model, view.Model), ev.Settings.Effort
		if tier := codex.ServiceTier(ev.Settings.ServiceTier); tier != "" {
			view.ServiceTier = tier
			view.ServiceTierRevision++
		}
	case appserver.ItemCompleted:
		delete(t.Files, ev.Item.ID)
		refresh = true
		if ev.Item.Type == "agentMessage" {
			t.Partial = ev.CompletedMessage(now)
			t.buffer = nil
			delta = t.Partial
			emit = true
		}
	}

	return EventEffects{
		Delta: delta, Emit: emit, Refresh: refresh,
		Publish: overviewChanged || ev.Kind == appserver.TurnStarted || ev.Kind == appserver.TurnCompleted ||
			ev.Kind == appserver.ThreadSettings || ev.Kind == appserver.ThreadReverted,
	}
}

func (t *Observation) ClearPartial() {
	t.Partial, t.buffer = "", nil
}

func (t *Observation) ClearTurnOutput() {
	t.ClearPartial()
	t.Failure, t.FailureKind = "", ""
}

// KeepNewer applies observations that arrived while an inventory call was in
// flight. Overview is independent of the metadata snapshot.
func (t *Observation) KeepNewer(newer Observation) {
	overview := t.Overview
	*t = newer
	t.Overview = overview
}
