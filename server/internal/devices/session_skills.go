package devices

import (
	"context"
	"encoding/json"
	"net/http"
	"time"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistantskills"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/devices/inputdelivery"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func (d *Devices) sessionSkillOwner() string {
	id := d.opts.ManagerID
	if id == "" {
		id = assistantwire.AssistantID
	}
	return "agents:" + id
}

func (d *Devices) getSessionSkills(w http.ResponseWriter, r *http.Request, m *Machine) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Header.Get(assistantwire.RoleHeader) != "full" {
		writeErr(w, http.StatusForbidden, assistantskills.ErrReference)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	var catalog assistantskills.Catalog
	err := m.call(ctx, "session.skills", map[string]any{"session_id": r.PathValue("sid"), "skill_owner": d.sessionSkillOwner()}, &catalog)
	if err != nil {
		apierr.Call(w, err)
		return
	}
	if catalog.Version != 1 {
		apierr.Call(w, &rpc.Error{Code: "skill_unavailable", Message: assistantskills.ErrReference.Error()})
		return
	}
	writeJSON(w, catalog)
}

// Only explicit selections need a catalog-capable node. Plain text remains independent of skill availability.
func (d *Devices) prepareSessionSkills(params json.RawMessage) (json.RawMessage, error) {
	type skillOwner struct {
		Owner string `json:"skill_owner"`
	}
	var fields struct {
		skillOwner
		Text string `json:"text"`
	}
	if err := json.Unmarshal(params, &fields); err != nil {
		return nil, err
	}
	refs, err := assistantskills.References(fields.Text)
	if err != nil {
		return nil, &rpc.Error{Code: "skill_unavailable", Message: err.Error(), Data: json.RawMessage(`{"delivered":"none"}`)}
	}
	if len(refs) == 0 || fields.Owner != "" {
		return params, nil
	}
	// Only a selection needs a projection. Leave the original text in the
	// request alongside the other fields owned by the caller.
	var out struct {
		inputdelivery.RequestFields
		skillOwner
	}
	if err := json.Unmarshal(params, &out); err != nil {
		return nil, err
	}
	out.Owner = d.sessionSkillOwner()
	return json.Marshal(out)
}

func refusalSessionSkillNode() error {
	return &rpc.Error{Code: "skill_unavailable", Message: assistantskills.ErrReference.Error(), Data: json.RawMessage(`{"delivered":"none"}`)}
}
