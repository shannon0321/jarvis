package inboxconsumers

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Specialists supplies the manager's ordinary worker lifecycle. No to-do or peer
// opening watches this session. The Inbox owns the assignment and its deliveries.
type Specialists interface {
	Computer(context.Context, hookwire.AgentTargetConfig) (string, error)
	Session(context.Context, string, string) (proto.Session, bool, error)
	Start(context.Context, string, hookwire.AgentTargetConfig) (proto.Session, error)
	Send(context.Context, string, string, hookwire.AgentTargetConfig, AgentDeliveryRequest) (bool, error)
}

// SpecialistMode keeps native execution separate from the role's right to mark
// assigned items. A model preset cannot grant a specialist full access.
func SpecialistMode(agent, role string) string {
	engine, _ := harnesspolicy.EngineOf(agent)
	if _, ok := engine.Permissions.Modes[harnesspolicy.ModeReadOnly]; ok {
		return harnesspolicy.ModeReadOnly
	}
	if role == "read_only" {
		return proto.ModePlan
	}
	return proto.ModeDefault
}

func reusable(c proto.Session, t hookwire.AgentTargetConfig) bool {
	mode := SpecialistMode(c.Agent, t.Role)
	if mode == harnesspolicy.ModeReadOnly && c.RunnerStale {
		return false
	}
	return c.SessionID != "" && c.Cwd == t.Cwd && (mode == proto.ModeDefault || c.PermissionMode == mode) && !c.Archived && !c.IsDeleted() && !c.Assistant && !c.IsSubagent && !c.OffLauncher && c.StartError == "" &&
		c.Status != proto.StatusOffline && c.Status != proto.StatusInterrupted && c.Status != proto.StatusBlocked && c.PendingInteractions == 0 &&
		c.PermissionMode != proto.ModeBypass && (c.Capabilities == nil || c.Capabilities.Send)
}

func (d *Domain) specialist(ctx context.Context, rule, prior string, t hookwire.AgentTargetConfig, req AgentDeliveryRequest) (string, bool, error) {
	host, st := d.deps.Specialists, d.deps.Store()
	machine, err := host.Computer(ctx, t)
	if err != nil {
		return "", false, err
	}
	var key, sid string
	if prior != "" {
		// An uncertain send may already have landed. Its once_id belongs to that session.
		id, ok := strings.CutPrefix(prior, "session:"+machine+"/")
		if !ok {
			return prior, false, Refused{Err: errors.New("inbox: retry destination changed")}
		}
		sid = id
	} else if t.ReuseKey != "" {
		// Routing and timing edits leave the worker intact. A different target starts clean.
		raw, _ := json.Marshal(t)
		key = rule + ":" + managerstore.BrickDigest(string(raw))
		sid, err = st.InboxAgent(ctx, machine, key)
		if err != nil {
			return "", false, err
		}
	}
	if sid != "" {
		c, found, err := host.Session(ctx, machine, sid)
		if err != nil {
			return "", false, err
		}
		if !found || c.SessionID != sid || !reusable(c, t) {
			if prior != "" {
				return prior, false, Refused{Err: errors.New("inbox: the original session is unavailable")}
			}
			sid = ""
		}
	}
	if sid == "" {
		c, err := host.Start(ctx, machine, t)
		if err != nil {
			return "", false, err
		}
		if !reusable(c, t) {
			return "", false, errors.New("inbox: worker did not start in a usable state")
		}
		sid = c.SessionID
		if t.Role == "" {
			t.Role = "worker"
		}
		if err := st.BindInboxAgent(ctx, machine, sid, t.Role, key); err != nil {
			return "", false, err
		}
	}
	ref := "session:" + machine + "/" + sid
	ids := make([]string, len(req.Batch.Items))
	for i, item := range req.Batch.Items {
		ids[i] = item.ItemID
	}
	if err := st.AddressInboxBatch(ctx, req.RunID, ref, ids); err != nil {
		return "", false, err
	}
	uncertain, err := host.Send(ctx, machine, sid, t, req)
	return ref, uncertain, err
}
