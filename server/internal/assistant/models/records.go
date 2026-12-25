package models

import (
	"context"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

var ErrModelConflict = i18n.Err("assistant-models.err_conflict")

type Record struct {
	Revision int64                      `json:"revision"`
	Binding  assistantwire.ModelBinding `json:"binding"`
	// Candidates: an extension's purpose only, what the user decided about its candidate models (model_candidates.go).
	Candidates *CandidateSetting `json:"candidates,omitempty"`
}

// CandidateSetting is what the user decided about an extension's candidates, stored on its purpose's record.
type CandidateSetting struct {
	Mode   string                       `json:"mode"`
	Custom []assistantwire.ModelBinding `json:"custom,omitempty"` // provider and model (empty: the provider's default)
}

// writeModelRecord is saveModelRecord that also sets an extension purpose's candidate setting when setCandidates
// (nil: the extension's own list); otherwise the stored setting is kept.
func (d *Domain) WriteModelRecord(ctx context.Context, key string, preserveCandidates bool, revision int64, b assistantwire.ModelBinding, candidates *CandidateSetting, setCandidates bool) error {
	st := d.store()
	if st == nil {
		return i18n.Err("assistant-models.err_no_database")
	}
	r := Record{Revision: revision + 1, Binding: b, Candidates: candidates}
	if !setCandidates && preserveCandidates { // a binding change keeps what the user decided about candidates
		var old Record
		if _, err := st.Setting(ctx, key, &old); err != nil {
			return err
		}
		if old.Revision != revision {
			return ErrModelConflict
		}
		r.Candidates = old.Candidates
	}
	if cas, ok := st.(interface {
		CompareSetting(context.Context, string, int64, any) (bool, error)
	}); ok {
		updated, err := cas.CompareSetting(ctx, key, revision, r)
		if err != nil {
			return err
		}
		if !updated {
			return ErrModelConflict
		}
		return nil
	}
	var old Record
	if _, err := st.Setting(ctx, key, &old); err != nil {
		return err
	}
	if old.Revision != revision {
		return ErrModelConflict
	}
	return st.PutSetting(ctx, key, r)
}
