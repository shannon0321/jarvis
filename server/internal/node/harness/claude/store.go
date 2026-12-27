package claude

import (
	"cmp"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/managerconf"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/sysmon"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

// A session's id is the Claude session it starts as, but a rewind goes on in another one (launch.NativeID), and
// `claude -p` transcripts are what the node's list of sessions not running leaves out as a script's runs. State keeps
// each session with the Claude session it continues and what it runs with, so a node started again lists it under
// its id, not running, its conversation read from that transcript meanwhile (the row names it: node/runtimetranscript.go),
// and a message resumes the same conversation under the same id.

// storedFor is how long a session not running stays listed, and kept: as long as the node lists the sessions not
// running of any other kind (its offline window).
const storedFor = 7 * 24 * time.Hour

// stored is one session in State.
type stored struct {
	Binding     *proto.LaunchBinding `json:"context_binding,omitempty"`
	Isolated    bool                 `json:"isolated,omitempty"`
	TaskWorker  bool                 `json:"task_worker,omitempty"`
	Session     string               `json:"session_id"`
	Native      string               `json:"native_id,omitempty"` // the Claude session it goes on in, when not its own
	Fork        *pendingFork         `json:"pending_fork,omitempty"`
	Launcher    string               `json:"launcher"`
	Cwd         string               `json:"cwd"`
	Workspace   string               `json:"workspace_id,omitempty"`
	Title       string               `json:"title,omitempty"`
	TitleSource proto.TitleSource    `json:"title_source,omitempty"`
	TitleManual bool                 `json:"title_manual,omitempty"`
	Mode        string               `json:"permission_mode,omitempty"`
	Model       string               `json:"model,omitempty"`
	Effort      string               `json:"effort,omitempty"`
	Archived    bool                 `json:"archived,omitempty"`
	LastStatus  string               `json:"last_status,omitempty"`
	TurnError   string               `json:"turn_error,omitempty"`
	StartedAt   time.Time            `json:"started_at"`
	UpdatedAt   time.Time            `json:"updated_at"`
	// Uncertain are the client IDs of inputs nobody knows Claude took: a repeat of one is told so by the next runner
	// too, never sent as new.
	Uncertain []string `json:"uncertain_inputs,omitempty"`
}

type pendingFork struct {
	Source string            `json:"source"`
	At     string            `json:"at,omitempty"`
	Items  []proto.Item      `json:"items,omitempty"`
	IDs    map[string]string `json:"native_ids,omitempty"`
}

// load lists the sessions State keeps, not running, until they are older than storedFor.
func (r *Runtime) load() error {
	list, err := r.readState()
	for _, v := range list {
		if s := r.restored(v); s != nil && v.listed(r.cfg.Clock.Now()) {
			r.sessions[v.Session], r.kept[v.Session] = s, v
		}
	}
	return err
}

func (r *Runtime) readState() ([]stored, error) {
	if r.cfg.State == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(r.cfg.State)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var list []stored
	return list, json.Unmarshal(raw, &list)
}

// listed: State's record is young enough to list again after a restart. A hand-over does not ask: the session was
// listed until then, and one refused for its age would belong to no runner.
func (v stored) listed(now time.Time) bool { return now.Sub(v.UpdatedAt) <= storedFor }

// restored is the session the record v keeps, not running; nil for an invalid record.
func (r *Runtime) restored(v stored) *session {
	if !validUUID(v.Session) || v.Native != "" && !validUUID(v.Native) {
		return nil
	}
	s := r.newSession(launch{Binding: v.Binding, Isolated: v.Isolated, TaskWorker: v.TaskWorker, ID: v.Session, NativeID: v.Native, Launcher: v.Launcher, Cwd: v.Cwd,
		Model: v.Model, Mode: v.Mode, Effort: v.Effort})
	s.native, s.stored = true, true
	if f := v.Fork; f != nil && (r.cfg.Transcript == nil || r.transcriptPath(s) == "") {
		s.launch.ResumeID, s.launch.ResumeAt, s.launch.Fork = f.Source, f.At, true
		s.native, s.stored = false, false
		s.pending, s.items[""], s.nativeIDs = f, slices.Clone(f.Items), maps.Clone(f.IDs)
		s.row.Rev = int64(len(f.Items))
		for _, item := range f.Items {
			if item.Kind == proto.KindText {
				s.row.LastText = shortText(item.Text)
			}
		}
	}
	for _, client := range v.Uncertain {
		s.sent["uncertain "+client] = &input{client: client, uncertain: errUncertain}
	}
	s.row.WorkspaceID, s.row.Archived = v.Workspace, v.Archived
	s.row.Title, s.row.TitleSource, s.row.TitleManual = v.Title, v.TitleSource, v.TitleManual
	s.row.Status, s.row.UpdatedAt, s.row.TurnError = v.LastStatus, v.UpdatedAt, v.TurnError
	s.goOffline()
	if v.Binding != nil {
		s.setFacets(func(f *proto.SessionFacets) { f.ContextBinding = v.Binding })
	}
	s.row.SetStartedAt(v.StartedAt)
	return s
}

// lastStatus keeps the last foreground observation across a release or restart.
// A record without an observation stays unknown, even after another adoption.
func (s *session) lastStatus() string {
	row := &s.row
	switch {
	case row.Status == proto.StatusOffline:
		if row.Capabilities != nil && row.Capabilities.StopCause == proto.StopIdle {
			return proto.StatusIdle
		}
		return ""
	case s.turn != "" || row.Status == proto.StatusWorking ||
		row.Status == proto.StatusBlocked || row.Facets != nil && row.Facets.Turn != nil && row.Facets.Turn.Open:
		return proto.StatusWorking
	default:
		return row.Status
	}
}

// goOffline captures the outcome before dropping the native turn.
func (s *session) goOffline() {
	if s.lastStatus() == proto.StatusWorking && s.row.TurnError == "" {
		s.row.TurnError = i18n.T(i18n.Default, "rpc-errors.companion_turn_lost")
	}
	harness.MarkOffline(&s.row)
	harness.EndWork(&s.row, s.row.UpdatedAt)
	s.turn = ""
}

// record is s as State keeps it; s.mu is held.
func (s *session) record() stored {
	row, l := s.row, s.launch
	rec := stored{Binding: l.Binding, Isolated: l.Isolated, TaskWorker: l.TaskWorker, Session: row.SessionID, Native: l.NativeID, Launcher: l.Launcher, Cwd: row.Cwd, Workspace: row.WorkspaceID,
		Title: row.Title, TitleSource: row.TitleSource, TitleManual: row.TitleManual, Mode: l.Mode, Model: l.Model,
		Effort: l.Effort, Archived: row.Archived, LastStatus: s.lastStatus(), TurnError: row.TurnError, StartedAt: row.StartedAt(), UpdatedAt: row.UpdatedAt}
	if l.Fork && s.pending == nil {
		s.pending = &pendingFork{Source: l.ResumeID, At: l.ResumeAt, Items: slices.Clone(s.items[""]), IDs: maps.Clone(s.nativeIDs)}
	}
	rec.Fork = s.pending
	for _, in := range s.sent {
		if in.uncertain != nil && in.client != "" {
			rec.Uncertain = append(rec.Uncertain, in.client)
		}
	}
	slices.Sort(rec.Uncertain)
	return rec
}

// transcript is the Claude session s's conversation is in now; s.mu is held.
func (s *session) transcript() string { return cmp.Or(s.launch.NativeID, s.launch.ID) }

var transcriptLimits = sysmon.CacheBudget()

func (s *session) restoreTranscript(path string) error {
	if path == "" || len(s.items[""]) > 0 {
		return nil
	}
	f := transcript.NewParsedFile(path, transcript.Sources{WindowBytes: transcriptLimits.Window, Claude: Reader{}, Agent: "claude"})
	items, err := f.Refresh()
	if err != nil {
		return err
	}
	for i, item := range items {
		id, _, _ := strings.Cut(item.ID, "#")
		s.nativeIDs[item.ID] = id
		item.Seq = i + 1
		items[i] = item
	}
	s.items[""] = items
	return nil
}

// keep writes State with rec as one session's record. A record that could not be written is not kept.
func (r *Runtime) keep(rec stored) error {
	if r.cfg.State == "" {
		return nil
	}
	r.storeMu.Lock()
	defer r.storeMu.Unlock()
	before, had := r.kept[rec.Session]
	r.kept[rec.Session] = rec
	err := r.writeLocked()
	if err != nil && had {
		r.kept[rec.Session] = before
	} else if err != nil {
		delete(r.kept, rec.Session)
	}
	return err
}

// keepSession keeps s as it is now.
func (r *Runtime) keepSession(s *session) error {
	s.mu.Lock()
	rec := s.record()
	s.mu.Unlock()
	return r.keep(rec)
}

// keepLogged is keep for a change that stands either way: the next write that succeeds keeps it.
func (r *Runtime) keepLogged(rec stored) {
	if err := r.keep(rec); err != nil {
		r.cfg.Logf("claude: write %s: %v", r.cfg.State, err)
	}
}

// forget drops a session that did not start from State.
func (r *Runtime) forget(id string) {
	if r.cfg.State == "" {
		return
	}
	r.storeMu.Lock()
	defer r.storeMu.Unlock()
	if _, had := r.kept[id]; had {
		delete(r.kept, id)
		if err := r.writeLocked(); err != nil {
			r.cfg.Logf("claude: write %s: %v", r.cfg.State, err)
		}
	}
}

func (r *Runtime) writeLocked() error {
	if r.draining {
		return nil // the current generation's runner writes State (Drain)
	}
	list := slices.SortedFunc(maps.Values(r.kept), func(a, b stored) int { return strings.Compare(a.Session, b.Session) })
	raw, err := json.Marshal(list)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(r.cfg.State), 0o700); err != nil {
		return err
	}
	return managerconf.WriteFileAtomic(r.cfg.State, raw, 0o600)
}

// listedRow is a row as runtime.sessions lists it, with the transcript the node reads its conversation from while
// State listed it and nothing ran it since (transcript); a session running has its items here.
type listedRow struct {
	row        proto.Session
	transcript string
}

// MarshalJSON is the row's own JSON with transcript after its fields: Session's JSON methods would drop the field from
// a struct that embeds it.
func (l listedRow) MarshalJSON() ([]byte, error) {
	row, err := json.Marshal(l.row)
	if err != nil || l.transcript == "" {
		return row, err
	}
	transcript, err := json.Marshal(l.transcript)
	if err != nil {
		return nil, err
	}
	return append(append(append(row[:len(row)-1], `,"transcript":`...), transcript...), '}'), nil
}
