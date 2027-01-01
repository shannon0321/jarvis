package harness

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// The host journals a quiet snapshot and seals its source before committing
// the next ownership epoch. A runner retains its fence across host changes.
// See AGENTS/operations/node-runners.md for the recovery protocol.

// Generation is a driver's side of the handover.
type Generation interface {
	Fences() *Ownership
	Snapshot(id string) (json.RawMessage, error)
	PrepareAdopt(id string, record json.RawMessage) error
	// Drain starts (true) or ends (false: the newer generation failed, and this one is current again) draining.
	Drain(on bool)
	// Release lets session id go: it runs no turn and holds no question (else ErrBusy), and its process is stopped.
	// A live release is authorized only after the successor has adopted the snapshot.
	Release(id string) (record json.RawMessage, err error)
	// Adopt installs a quiet snapshot to resume on the next message.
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
	Preserved bool            `json:"preserved,omitempty"`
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
func ReleaseOffline(entries []OfflineTransfer, commit bool, release func(string, bool, bool, json.RawMessage) (json.RawMessage, error)) map[string]bool {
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
		record, err := release(e.SessionID, true, commit, expected)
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
	case "runtime.drain", "runtime.prepare_release", "runtime.seal", "runtime.prepare_adopt", "runtime.ownership", "runtime.writer", "runtime.release", "runtime.adopt", "runtime.generation_capabilities", "runtime.offline_sessions", "runtime.offline_records", "runtime.release_batch", "runtime.adopt_batch":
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
		done, err := g.Fences().reserveRole(g, method)
		if err != nil {
			return nil, err
		}
		defer done()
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
		if method == "runtime.adopt_batch" || request.Commit {
			if err := g.Fences().batch(batch, entries, request.Commit); err != nil {
				return nil, err
			}
		} else if err := batch.ReleaseOffline(entries, false); err != nil {
			return nil, err
		}
		if method == "runtime.adopt_batch" {
			for i := range entries {
				entries[i].Record = nil
			}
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
		return g.Fences().changeRole(g, p.Draining)
	case "runtime.prepare_release", "runtime.seal", "runtime.prepare_adopt", "runtime.ownership", "runtime.writer", "runtime.release", "runtime.adopt":
		if !proto.ValidLifecycleSession(p.SessionID) || p.Epoch < 0 {
			return nil, &rpc.Error{Code: "invalid_request"}
		}
		done, err := g.Fences().reserveRole(g, method)
		if err != nil {
			return nil, err
		}
		defer done()
		return g.Fences().transition(g, method, p.SessionID, p.Epoch, p.Record)
	}
	return nil, errors.New("not a handover call: " + method)
}
