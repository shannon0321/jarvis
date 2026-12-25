// Package tiersync moves the idle sessions of open tasks bound to a model tier onto the tier's new model and effort
// when the owner edits the tier with apply_to_idle_sessions (persona_settings model_profiles.tiers). A busy, stopped
// or other-launcher session keeps its model: it is reported, never interrupted or restarted on another launcher.
package tiersync

import (
	"context"
	"fmt"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The roles a binding's session plays on its task.
const (
	RoleWorker     = "worker"
	RoleSupervisor = "supervisor"
)

// Binding is one session of an open task and the tier it runs on.
type Binding struct {
	TodoID, Role, Machine, Session, Tier string
}

// Sessions reads a session's current row and changes the model and effort of a live one in place (session.modes).
type Sessions interface {
	Session(ctx context.Context, machine, session string) (proto.Session, bool)
	ApplyModel(ctx context.Context, machine, session, model, effort string) error
}

type Dependencies struct {
	Sessions Sessions
}

type Domain struct {
	sessions Sessions
}

func New(deps Dependencies) *Domain {
	return &Domain{sessions: deps.Sessions}
}

// Report is what Apply did: the sessions moved, and those left as they were with why.
type Report struct {
	Updated []string
	Skipped []string
}

// Apply moves every binding on tier name onto tier t when its session is live and idle on t's launcher.
func (d *Domain) Apply(ctx context.Context, name string, t assistantwire.ModelTier, bindings []Binding) Report {
	var r Report
	for _, b := range bindings {
		if b.Tier != name || b.Session == "" {
			continue
		}
		ref := fmt.Sprintf("%s/%s (%s of %s)", b.Machine, b.Session, b.Role, b.TodoID)
		row, ok := d.sessions.Session(ctx, b.Machine, b.Session)
		why := skip(row, ok, t)
		if why == "" {
			if err := d.sessions.ApplyModel(ctx, b.Machine, b.Session, t.Model, t.Effort); err != nil {
				why = err.Error()
			}
		}
		if why != "" {
			r.Skipped = append(r.Skipped, ref+": "+why)
			continue
		}
		r.Updated = append(r.Updated, ref)
	}
	return r
}

// skip is why session row (listed: ok) keeps its model; "" when it moves onto t.
func skip(row proto.Session, ok bool, t assistantwire.ModelTier) string {
	switch {
	case !ok || row.Status == proto.StatusOffline || row.Status == proto.StatusInterrupted:
		return "not running (agent_send it text with the model to resume it on it)"
	case row.AtWork() || row.Status == proto.StatusBlocked || row.State == proto.StateNeedsYou || len(row.Queued) > 0:
		return "busy (it keeps its model until you switch it with agent_send when it is idle)"
	case t.Launcher != "" && row.Launcher != t.Launcher:
		return "runs on launcher " + row.Launcher + ", not the tier's " + t.Launcher
	case t.Model == "" || row.Model == t.Model && (t.Effort == "" || row.Effort == t.Effort):
		return "already on the tier's model"
	}
	return ""
}

// Line is the report as task text for the tool's reply.
func (r Report) Line() string {
	line := fmt.Sprintf("Idle sessions moved to the new model: %d", len(r.Updated))
	if len(r.Updated) > 0 {
		line += " (" + strings.Join(r.Updated, "; ") + ")"
	}
	if len(r.Skipped) > 0 {
		line += fmt.Sprintf(". Left as they were: %d (%s)", len(r.Skipped), strings.Join(r.Skipped, "; "))
	}
	return line + "."
}
