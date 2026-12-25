package assistant

import (
	"encoding/json"
	"errors"
	"net/http"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistant/agentsdisplay"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// The Agents routes include display options and the triage switches.

func (s *Service) agentRoutes() {
	s.agentsDisplay = agentsdisplay.New(func() any { return s.store() })
	s.agentsDisplay.Register(s.handle, fullRole)
	s.handle("GET /api/v1/agents/triage", func(w http.ResponseWriter, r *http.Request) {
		sw, err := s.readTriageSwitches(r.Context())
		if err != nil {
			apierr.Write(w, http.StatusServiceUnavailable, i18n.Err("assistant-agents_work.read_switches_error", i18n.Args{"error": err.Error()}))
			return
		}
		apierr.WriteJSON(w, sw)
	})
	s.handle("PUT /api/v1/agents/triage", func(w http.ResponseWriter, r *http.Request) {
		if !fullRole(r) {
			apierr.Write(w, http.StatusForbidden, errors.New("read-only role cannot change the triage"))
			return
		}
		var in TriageSwitches
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&in); err != nil {
			apierr.Write(w, http.StatusBadRequest, err)
			return
		}
		// An app that does not know the reminder's switch (#5096) leaves it as it was. While the saved switches cannot be
		// read, a PUT still goes through (it saves the whole set): then the reminder's switch it leaves out is the default.
		prev, _ := s.readTriageSwitches(r.Context())
		in.AutoContinue = false
		in.TransientRetry = new(false)
		if in.ReplyReminder == nil {
			in.ReplyReminder = prev.ReplyReminder
		}
		switch {
		case in.ReplyReminderMinutes == 0:
			in.ReplyReminderMinutes = prev.ReplyReminderMinutes
		case in.ReplyReminderMinutes < 0:
			in.ReplyReminderMinutes = 0 // back to the default
		}
		if err := s.putTriageSwitches(r.Context(), in); err != nil {
			apierr.Write(w, http.StatusServiceUnavailable, err)
			return
		}
		apierr.WriteJSON(w, in)
	})
}
