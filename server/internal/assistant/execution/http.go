package execution

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

type Resume func(context.Context, string, assistantwire.ResumeExecution) (bool, error)

func RegisterRoutes(handle func(string, http.HandlerFunc), allowed func(*http.Request) bool, resume Resume) {
	handle("POST "+assistantwire.ExecutionResume, func(w http.ResponseWriter, r *http.Request) {
		if !allowed(r) {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		var request assistantwire.ResumeExecution
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&request) != nil ||
			request.Machine == "" || request.Session == "" || request.At.IsZero() {
			apierr.WriteCode(w, http.StatusBadRequest, "execution_invalid", i18n.Err("assistant-tasks.execution_invalid"))
			return
		}
		changed, err := resume(r.Context(), r.PathValue("id"), request)
		switch {
		case err != nil:
			apierr.WriteCode(w, http.StatusServiceUnavailable, "execution_unavailable", i18n.Err("assistant-tasks.execution_unavailable"))
		case !changed:
			apierr.WriteCode(w, http.StatusConflict, "execution_changed", i18n.Err("assistant-tasks.execution_changed"))
		default:
			w.WriteHeader(http.StatusNoContent)
		}
	})
}
