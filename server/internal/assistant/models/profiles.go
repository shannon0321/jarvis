package models

import (
	"context"
	"maps"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

const (
	ProfilesKey      = "model_profiles"
	ProfileStateKey  = "model_profiles.state"
	SeededProfile    = "performance"
	maxProfileEvents = 50
)

// Profile is a named set of tiers: what an Agent started on one runs on (startAgent's and task_plan's tier).
type Profile struct {
	ID          string                             `json:"id"`
	Name        string                             `json:"name"`
	Description string                             `json:"description,omitempty"`
	Tiers       map[string]assistantwire.ModelTier `json:"tiers,omitempty"`
	UpdatedAt   time.Time                          `json:"updated_at"`
}

// ProfileActor is who edited a profile: a device (its name, from the hub), the hub's own token, the
// assistant (a conversation's tool call), or the manager itself (system: the templates' first use).
type ProfileActor struct {
	Kind string `json:"kind"` // device, hub, assistant, system
	Name string `json:"name,omitempty"`
}

// ModelProfileEvent is one entry of the history.
type ModelProfileEvent struct {
	At      time.Time    `json:"at"`
	Action  string       `json:"action"` // save, seed; in older histories also switch, rollback, delete
	From    string       `json:"from,omitempty"`
	To      string       `json:"to,omitempty"` // the profile it is about
	By      ProfileActor `json:"by"`
	Changed []string     `json:"changed,omitempty"` // a tier edit: tiers.<name>
}

type ProfileSet struct {
	Revision int64     `json:"revision"`
	Profiles []Profile `json:"profiles"`
}

type ProfileState struct {
	Active string              `json:"active,omitempty"` // the profile in use ("" none yet)
	At     time.Time           `json:"at,omitzero"`
	By     ProfileActor        `json:"by,omitzero"`
	Events []ModelProfileEvent `json:"events,omitempty"` // oldest first, the last maxProfileEvents
}

// SeedProfile marks SeededProfile in use when the templates are made (modelProfilesLocked said so).
func (d *Domain) SeedProfile(st *ProfileState) {
	if st.Active != "" {
		return
	}
	now := d.now().UTC()
	st.Active, st.At, st.By = SeededProfile, now, ProfileActor{Kind: "system"}
	st.Record(ModelProfileEvent{At: now, Action: "seed", To: SeededProfile, By: st.By})
}

func (st *ProfileState) Record(e ModelProfileEvent) {
	st.Events = append(st.Events, e)
	if n := len(st.Events) - maxProfileEvents; n > 0 {
		st.Events = slices.Delete(st.Events, 0, n)
	}
}

func ReadProfiles(ctx context.Context, d *Domain) (ProfileSet, bool, error) {
	var ps ProfileSet
	st := d.store()
	if st == nil {
		return ps, false, i18n.Err("assistant-models.err_no_database")
	}
	ok, err := st.Setting(ctx, ProfilesKey, &ps)
	return ps, ok, err
}

func (d *Domain) ReadProfileState(ctx context.Context) (ProfileState, error) {
	var state ProfileState
	st := d.store()
	if st == nil {
		return state, i18n.Err("assistant-models.err_no_database")
	}
	_, err := st.Setting(ctx, ProfileStateKey, &state)
	return state, err
}

// PutProfileSettings requires an atomic write so a failing update leaves every setting intact.
func (d *Domain) PutProfileSettings(ctx context.Context, values map[string]any) error {
	st := d.store()
	if st == nil {
		return i18n.Err("assistant-models.err_no_database")
	}
	if tx, ok := st.(interface {
		PutSettings(context.Context, map[string]any) error
	}); ok {
		return tx.PutSettings(ctx, values)
	}
	return i18n.Err("assistant-model_profiles.err_atomic_store")
}

// ProfileTemplates are the two starting profiles, both with tiers made from the current configuration.
func ProfileTemplates(d *Domain, l i18n.Lang, tiers map[string]assistantwire.ModelTier) ProfileSet {
	var ps ProfileSet
	now := d.now().UTC()
	for _, id := range []string{"performance", "economy"} {
		ps.Profiles = append(ps.Profiles, Profile{ID: id, Name: i18n.T(l, "assistant-model_profiles.name_"+id),
			Description: i18n.T(l, "assistant-model_profiles.about_"+id), Tiers: maps.Clone(tiers), UpdatedAt: now})
	}
	ps.Revision = 1
	return ps
}
