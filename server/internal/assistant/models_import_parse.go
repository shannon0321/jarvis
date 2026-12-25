package assistant

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistant/models"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// parsePasteRoute answers POST /api/v1/launchers/import/parse {text}: the drafts of the pasted text, the shell aliases'
// named as an import would name them (importName, models.ClaimImportName against importTaken), each with its matches.
func (s *Service) parsePasteRoute(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Text string `json:"text"`
	}
	errText := i18n.Err("assistant-models_import.err_text_required")
	if err := decodeBody(w, r, &in, 256<<10); err != nil {
		writeBodyErr(w, err, errText) // a decoding error may quote the text
		return
	}
	if strings.TrimSpace(in.Text) == "" {
		apierr.Write(w, http.StatusBadRequest, errText)
		return
	}
	res := models.ParsePaste(in.Text)
	if len(res.Drafts) > 0 {
		ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
		defer cancel()
		s.models.mu.Lock()
		stored, err := s.readStoredLaunchers(ctx)
		s.models.mu.Unlock()
		if err == nil {
			err = models.MatchPaste(res.Drafts, stored, s.openKey)
		}
		if err != nil {
			apierr.Write(w, http.StatusInternalServerError, err)
			return
		}
		if slices.ContainsFunc(res.Drafts, func(d models.PasteDraft) bool { return d.Provider.Name != "" }) {
			rc, _ := s.zshrcLaunchersLastSeen(ctx)
			taken := s.importTaken(ctx, rc, stored)
			for i := range res.Drafts {
				if p := &res.Drafts[i].Provider; p.Name != "" {
					p.Name = models.ClaimImportName(taken, p.Name)
				}
			}
		}
	}
	apierr.WriteJSON(w, res)
}
