package assistant

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/sessionread"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

const deviceSessionSeen = "session.seen"

var seenCallTimeout = 15 * time.Second

func (s *Service) newSessionReadBook() *sessionread.Book {
	return sessionread.New(sessionread.Dependencies{
		Views:       func() sessionread.Views { return s.fleetStore() },
		Completions: storeOf[sessionread.Completions](s),
		NoTable:     errNoTable, Logf: s.logf,
	})
}

func (s *Service) retrySeen(ctx context.Context) {
	if s.sessionReads.Load(ctx) {
		for _, m := range s.fleetMachines() {
			s.publishSessions(m.ID)
		}
	}
}

func (s *Service) markSeen(ctx context.Context, machine, session string) {
	s.markSessionSeen(ctx, machine, session, time.Time{}, managerstore.SessionView{})
}

func (s *Service) markSessionSeen(ctx context.Context, machine, session string, completedAt time.Time, view managerstore.SessionView) {
	view.SeenAt = time.Now().UTC()
	if s.sessionReads.Mark(ctx, machine, session, completedAt, view) {
		s.SessionSeen(ctx, SessionSeen{MachineID: machine, SessionID: session, At: view.SeenAt})
		s.publishSessions(machine)
		s.seenToRuntime(machine, session)
	}
}

// seenToRuntime tells the node of a runtime's session the user saw, while its node lists it as unread (done), #6299: a
// runtime that keeps an unread mark of its own (Paseo's requiresAttention) clears it, so the session is not unread in
// the runtime's own app as well. In the background, best effort; a node too old for it says nothing is known of it.
func (s *Service) seenToRuntime(machine, session string) {
	row, ok := s.nodeSession(machine, session)
	if !ok || row.SourceKind != proto.SourceRuntime || row.Status != proto.StatusDone {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), seenCallTimeout)
		defer cancel()
		err := s.nodeCall(ctx, machine, deviceSessionSeen, map[string]any{"session_id": session}, nil)
		var re *rpc.Error
		if err != nil && !(errors.As(err, &re) && strings.HasPrefix(re.Message, "unknown method")) {
			s.logf("seen %s on %s: %v", session, machine, err)
		}
	}()
}
