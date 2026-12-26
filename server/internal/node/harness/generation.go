package harness

import (
	"crypto/sha256"
	"encoding/hex"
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

// OfflineTransfer carries the host's epoch with an individual handover result.
type OfflineTransfer struct {
	SessionID string          `json:"session_id"`
	Epoch     int64           `json:"epoch"`
	Record    json.RawMessage `json:"record,omitempty"`
	Error     *rpc.Error      `json:"error,omitempty"`
	Before    *string         `json:"before,omitempty"`
}

// OfflineBatch prepares a release or removes records already kept in the host journal.
type OfflineBatch struct {
	Entries []OfflineTransfer `json:"entries"`
	Commit  bool              `json:"commit,omitempty"`
}

type offlineGeneration interface {
	ReleaseOffline([]OfflineTransfer, bool) error
	AdoptOffline([]OfflineTransfer) error
}

type offlineInventory interface{ OfflineSessions() []string }

// OfflineRecordFingerprint identifies the target record before adoption.
func OfflineRecordFingerprint(record []byte) string {
	sum := sha256.Sum256(record)
	return hex.EncodeToString(sum[:])
}

func (e *OfflineTransfer) Refuse(err error) {
	if !errors.As(err, &e.Error) {
		e.Error = &rpc.Error{Message: err.Error()}
	}
}

// ReleaseOffline collects the prepared records or the IDs the driver removed after adoption.
func ReleaseOffline(entries []OfflineTransfer, commit bool, release func(string, bool, json.RawMessage) (json.RawMessage, error)) map[string]bool {
	var ids map[string]bool
	if commit {
		ids = make(map[string]bool, len(entries))
	}
	for i := range entries {
		e := &entries[i]
		var expected json.RawMessage
		if commit {
			expected = e.Record
		}
		record, err := release(e.SessionID, true, expected)
		e.Record = nil
		if err != nil {
			e.Refuse(err)
			continue
		}
		if commit {
			ids[e.SessionID] = true
		} else {
			e.Record = record
		}
	}
	return ids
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
	switch method {
	case "runtime.drain", "runtime.release", "runtime.adopt", "runtime.generation_capabilities", "runtime.offline_sessions", "runtime.offline_records", "runtime.release_batch", "runtime.adopt_batch":
		return true
	}
	return false
}

// GenerationCall answers a handover call with g.
func GenerationCall(g Generation, method string, raw json.RawMessage) (any, error) {
	switch method {
	case "runtime.generation_capabilities":
		_, ok := g.(offlineGeneration)
		return map[string]bool{"offline_batch": ok}, nil
	case "runtime.offline_sessions":
		if r, ok := g.(offlineInventory); ok {
			return r.OfflineSessions(), nil
		}
		return nil, &rpc.Error{Code: "unsupported"}
	case "runtime.offline_records", "runtime.release_batch", "runtime.adopt_batch":
		batch, ok := g.(offlineGeneration)
		if !ok {
			return nil, &rpc.Error{Code: "unsupported"}
		}
		if _, draining := g.Held(); draining != (method == "runtime.release_batch") {
			return nil, &rpc.Error{Code: "generation_state"}
		}
		var request OfflineBatch
		if err := json.Unmarshal(raw, &request); err != nil {
			return nil, err
		}
		if request.Commit && method != "runtime.release_batch" {
			return nil, &rpc.Error{Code: "invalid_request"}
		}
		entries := request.Entries
		seen := make(map[string]bool, len(entries))
		wantsRecord := method == "runtime.adopt_batch" || request.Commit
		for _, e := range entries {
			if !proto.ValidLifecycleSession(e.SessionID) || seen[e.SessionID] || e.Epoch < 0 || e.Error != nil ||
				e.Before != nil && method != "runtime.adopt_batch" ||
				wantsRecord != (len(e.Record) > 0 && string(e.Record) != "null") {
				return nil, &rpc.Error{Code: "invalid_request"}
			}
			seen[e.SessionID] = true
		}
		if method == "runtime.adopt_batch" {
			if err := batch.AdoptOffline(entries); err != nil {
				return nil, err
			}
			for i := range entries {
				entries[i].Record = nil
			}
		} else if err := batch.ReleaseOffline(entries, request.Commit); err != nil {
			return nil, err
		}
		if method == "runtime.offline_records" {
			for i := range entries {
				if e := &entries[i]; e.Error == nil {
					digest := OfflineRecordFingerprint(e.Record)
					e.Before, e.Record = &digest, nil
				}
			}
		}
		return entries, nil
	}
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
