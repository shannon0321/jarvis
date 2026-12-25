package harness

import (
	"encoding/json"
	"errors"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// A built-in driver run in a runner (noderunner) hands its sessions from one generation to the next: once the
// installed build's runner says hello, the host tells the older one to drain (runtime.drain), and at each of its
// sessions' turn boundaries moves the session over: runtime.release takes it from the old runner with what the
// driver keeps of it (its record in the driver's state file), runtime.adopt gives that record to the new one, which
// resumes the conversation on its next message. A turn is never cut for it (AGENTS/operations/node-runners.md).
//
// While it drains, a runner keeps only the sessions it runs and writes no state file: the current generation does,
// and a record it would write over is that generation's to keep. The epoch each call carries is the host's count of
// the session's moves; a runner gives it back, so the host applies an answer only to the move it asked for.

// Generation is a driver's side of the handover.
type Generation interface {
	// Drain starts (true) or ends (false: the newer generation failed, and this one is current again) draining.
	Drain(on bool)
	// Release lets session id go: it runs no turn and holds no question (else ErrBusy), and its process is stopped.
	// The record is what the next generation adopts.
	Release(id string) (record json.RawMessage, err error)
	// Adopt takes a session another generation released, not running, to resume on its next message.
	Adopt(id string, record json.RawMessage) error
	// Held is how many sessions it keeps, and whether it drains: a draining runner that keeps none steps aside.
	Held() (sessions int, draining bool)
}

// ErrBusy refuses a release while the session works: the host asks again at its turn's end.
var ErrBusy = &rpc.Error{Code: "agent_busy", Message: "the session is at work: a turn, a command, a timer or an open question"}

// SessionWorkBlocker names the observed work in a session row for handoff diagnostics.
func SessionWorkBlocker(s *proto.Session) string {
	switch {
	case s.PendingInteractions > 0 || s.State == proto.StateNeedsYou:
		return "interaction"
	case len(s.Background) > 0:
		switch s.Background[0].Kind {
		case proto.TaskKindShell:
			return "command"
		case proto.TaskKindAgent:
			return "subagent"
		case proto.TaskKindMonitor:
			return "monitor"
		case proto.TaskKindWorkflow:
			return "workflow"
		}
		return "background_work"
	case s.Starting:
		return "start"
	case s.State == proto.StateWorking || s.Status == proto.StatusWorking:
		return "turn"
	case s.AtWork():
		return "subagent"
	}
	return ""
}

// GenerationMethod reports whether method is a handover call (GenerationCall answers it).
func GenerationMethod(method string) bool {
	return method == "runtime.drain" || method == "runtime.release" || method == "runtime.adopt"
}

// GenerationCall answers a handover call with g.
func GenerationCall(g Generation, method string, raw json.RawMessage) (any, error) {
	var p struct {
		Draining  bool            `json:"draining"`
		SessionID string          `json:"session_id"`
		Epoch     int64           `json:"epoch"`
		Record    json.RawMessage `json:"record"`
	}
	if err := json.Unmarshal(raw, &p); err != nil {
		return nil, err
	}
	switch method {
	case "runtime.drain":
		g.Drain(p.Draining)
		held, _ := g.Held()
		return map[string]any{"held": held}, nil
	case "runtime.release":
		record, err := g.Release(p.SessionID)
		if err != nil {
			return nil, err
		}
		return map[string]any{"session_id": p.SessionID, "epoch": p.Epoch, "record": record}, nil
	case "runtime.adopt":
		if len(p.Record) == 0 {
			return nil, errors.New("runtime.adopt: no record")
		}
		if err := g.Adopt(p.SessionID, p.Record); err != nil {
			return nil, err
		}
		return map[string]any{"session_id": p.SessionID, "epoch": p.Epoch}, nil
	}
	return nil, errors.New("not a handover call: " + method)
}
