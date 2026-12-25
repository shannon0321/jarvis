package recovery

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/prompts"
)

// revertBodyMax bounds POST revert's body, which carries nothing ({}).
const revertBodyMax = 1 << 10

// Register serves the recovery outside the chat: the setup in effect, the last known good one and the probation, and
// the way back to that setup. full admits the owner's own devices only.
func (d *Domain) Register(handle func(string, http.HandlerFunc), full func(http.ResponseWriter, *http.Request) bool) {
	handle(assistantwire.RecoveryRoute, func(w http.ResponseWriter, r *http.Request) {
		if !full(w, r) {
			return
		}
		st, err := d.Status(r.Context())
		if err != nil {
			apierr.Write(w, http.StatusInternalServerError, err)
			return
		}
		apierr.WriteJSON(w, st)
	})
	handle(assistantwire.RecoveryRevertRoute, func(w http.ResponseWriter, r *http.Request) {
		if !full(w, r) {
			return
		}
		var in struct{}
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, revertBodyMax)).Decode(&in); err != nil && !errors.Is(err, io.EOF) {
			apierr.Write(w, http.StatusBadRequest, err)
			return
		}
		st, err := d.Revert(r.Context())
		switch {
		case errors.Is(err, ErrNothingToRevert):
			apierr.WriteCode(w, http.StatusConflict, assistantwire.CodeNothingToRevert, err)
		case err != nil:
			apierr.Write(w, http.StatusInternalServerError, err)
		default:
			apierr.WriteJSON(w, assistantwire.RecoveryRevert{Reverted: true, Recovery: st})
		}
	})
}

// Text is persona_settings assistant.recovery's get: the setup in effect, the last known good one and the probation.
func (d *Domain) Text(ctx context.Context) (string, error) {
	st, err := d.Status(ctx)
	if err != nil {
		return "", err
	}
	return prompts.RenderRecoveryStatus(statusWords(st, false)), nil
}

// Restore is assistant.recovery's restore: back to the last known good setup. With nothing to go back to it refuses
// with the status, which says why.
func (d *Domain) Restore(ctx context.Context) (string, error) {
	st, err := d.Revert(ctx)
	if errors.Is(err, ErrNothingToRevert) {
		if st, err = d.Status(ctx); err == nil {
			err = errors.New(prompts.RenderRecoveryStatus(statusWords(st, false)))
		}
	}
	if err != nil {
		return "", err
	}
	return prompts.RenderRecoveryStatus(statusWords(st, true)), nil
}

func statusWords(st assistantwire.Recovery, restored bool) prompts.RecoveryStatus {
	words := func(s assistantwire.MainSetup) prompts.RecoverySetup {
		return prompts.RecoverySetup{Launcher: s.Launcher, Model: s.Model, Effort: s.Effort, Machine: s.MachineID}
	}
	out := prompts.RecoveryStatus{Restored: restored, Current: words(st.Current), CanRestore: st.CanRevert}
	if g := st.LastKnownGood; g != nil {
		out.Good = &prompts.RecoveryGood{RecoverySetup: words(g.MainSetup), At: g.At.Format(time.RFC3339)}
	}
	if p := st.Probation; p != nil {
		out.Probation = &prompts.RecoveryProbation{Key: p.Key, Since: p.Since.Format(time.RFC3339)}
	}
	return out
}
