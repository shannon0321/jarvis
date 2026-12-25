package conditions

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

func (d *Domain) RegisterRoutes(handle func(string, http.HandlerFunc)) {
	handle("POST "+assistantwire.ConditionCallback, d.receive)
}

func (d *Domain) receive(w http.ResponseWriter, r *http.Request) {
	token := r.URL.Query().Get("token")
	if len(token) != 48 {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, assistantwire.ConditionCallbackMaxBody))
	if err != nil {
		w.WriteHeader(http.StatusRequestEntityTooLarge)
		return
	}
	err = d.Callback(r.Context(), token, json.RawMessage(body))
	switch {
	case errors.Is(err, ErrNotFound):
		w.WriteHeader(http.StatusNotFound)
	case err != nil:
		apierr.WriteCode(w, http.StatusServiceUnavailable, "conditions_unavailable", i18n.Err("assistant-tasks.conditions_unavailable"))
	default:
		w.WriteHeader(http.StatusNoContent)
	}
}
