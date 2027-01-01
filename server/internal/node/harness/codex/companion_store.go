package codex

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/managerconf"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A companion session has two ids: Persona's (the one the hub named, or "<dialect>-<hex>"), given before its app-server
// starts because the session's tools are issued for it, and the native thread's, which Codex picks at thread/start. Only
// the companion knows the pair. State keeps it, with what the row says while no app-server runs the thread, so a node
// started again lists the conversation under the same id (a to-do, a pin and Persona's name for it stay linked), names
// its thread (codex_thread) so the node does not list that thread a second time as Codex history, and resumes the same
// thread under the same id, in the mode, on the model and with the effort it ran with, and a switch picked for its
// next turn still waiting.

// storedFor is how long a session not running stays listed, and kept: as long as the node lists the sessions not
// running of any other kind (its offline window).
const storedFor = 7 * 24 * time.Hour

// stored is one session in State.
type stored struct {
	Turns          *proto.TurnReceipts  `json:"turn_receipts,omitempty"`
	ContextBinding *proto.LaunchBinding `json:"context_binding,omitempty"`
	Session        string               `json:"session_id"`
	Thread         string               `json:"thread"`
	Launcher       string               `json:"launcher"`
	Cwd            string               `json:"cwd"`
	Title          string               `json:"title,omitempty"`
	TitleSource    proto.TitleSource    `json:"title_source,omitempty"`
	TitleManual    bool                 `json:"title_manual,omitempty"`
	Mode           string               `json:"permission_mode,omitempty"`
	Model          string               `json:"model,omitempty"`
	Effort         string               `json:"effort,omitempty"`
	Switch         *proto.PendingSwitch `json:"pending_switch,omitempty"`
	Archived       bool                 `json:"archived,omitempty"`
	ResumeOnSend   bool                 `json:"resume_on_send,omitempty"`
	LastStatus     string               `json:"last_status,omitempty"`
	TurnError      string               `json:"turn_error,omitempty"`
	StartedAt      time.Time            `json:"started_at"`
	UpdatedAt      time.Time            `json:"updated_at"`

	TurnInterrupted bool `json:"turn_interrupted,omitempty"`
	// Unknown are the message IDs nobody knows the app-server took: a repeat of one is told so by the next runner too.
	Unknown []string `json:"unknown_deliveries,omitempty"`
}

// load lists the sessions State keeps, not running, until they are older than storedFor.
func (r *Runtime) load() error {
	list, err := r.readState()
	for _, v := range list {
		if s := r.restored(v); s != nil && v.listed(r.cfg.Clock.Now()) {
			r.sessions[v.Session] = s
		}
	}
	return err
}

func (r *Runtime) readState() ([]stored, error) {
	return readCompanionState(r.cfg.State)
}

func readCompanionState(path string) ([]stored, error) {
	if path == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var list []stored
	return list, json.Unmarshal(raw, &list)
}

// StoredThreadLaunchers finds the saved session for a native thread and
// returns its launcher. If it was taken over, the current claim wins.
func StoredThreadLaunchers(path string) map[string]string {
	rows, err := readCompanionState(path)
	if err != nil {
		return nil
	}
	claims := make(map[string]stored, len(rows))
	for _, row := range rows {
		if row.Thread == "" || row.Session == "" {
			continue
		}
		previous, exists := claims[row.Thread]
		if !exists || PreferThreadClaim(row.Session, !row.Archived, row.UpdatedAt, previous.Session, !previous.Archived, previous.UpdatedAt) {
			claims[row.Thread] = row
		}
	}
	out := make(map[string]string, len(claims))
	for thread, row := range claims {
		out[thread] = row.Launcher
	}
	return out
}

// listed: State's record is young enough to list again after a restart. A hand-over does not ask: the session was
// listed until then, and one refused for its age would belong to no runner.
func (v stored) listed(now time.Time) bool {
	return v.Turns != nil && len(v.Turns.Pending) > 0 || now.Sub(v.UpdatedAt) <= storedFor
}

// restored is the session the record v keeps, not running; nil for an invalid record.
func (r *Runtime) restored(v stored) *companionSession {
	if !proto.ValidLifecycleSession(v.Session) || v.Thread == "" {
		return nil
	}
	s := r.newSession(Profile{Name: v.Launcher}, v.Cwd)
	s.row.SessionID, s.history, s.row.SourceThreadID = v.Session, v.Session, v.Thread
	s.row.Title, s.row.TitleSource, s.row.TitleManual = v.Title, v.TitleSource, v.TitleManual
	s.initialPermission(v.Mode)
	s.row.Model, s.row.Effort, s.row.PendingSwitch = v.Model, v.Effort, v.Switch
	if v.ContextBinding != nil {
		s.row.Facets = &proto.SessionFacets{ContextBinding: v.ContextBinding}
	}
	s.row.Archived = v.Archived
	s.row.UpdatedAt, s.row.TurnError = v.UpdatedAt, v.TurnError
	s.row.TurnInterrupted = v.TurnInterrupted
	if v.Turns != nil {
		s.row.SetTurnReceipts(v.Turns)
	}
	harness.RestoreOffline(&s.row, v.LastStatus)
	s.row.SetStartedAt(v.StartedAt)
	s.ready, s.stored = true, true
	s.resumeOnSend = v.ResumeOnSend
	for _, id := range v.Unknown {
		s.deliveries[id] = delivery{unknown: true}
	}
	return s
}

// saveLocked writes State: each session of the companion's own (not a thread another one spawned) whose thread it knows,
// and those it is about to list (adding). What load left out as too old is gone with it.
func (r *Runtime) saveLocked(adding ...*companionSession) error {
	if r.cfg.State == "" || r.draining { // a draining runner leaves State to the current generation (generation.go)
		return nil
	}
	rows := make(map[string]*companionSession, len(r.sessions)+len(adding))
	for id, s := range r.sessions {
		if s.ready {
			rows[id] = s
		}
	}
	for _, s := range adding {
		rows[s.row.SessionID] = s
	}
	list := make([]stored, 0, len(rows))
	for _, s := range rows {
		if !s.row.IsSubagent && s.row.SourceThreadID != "" {
			list = append(list, s.record())
		}
	}
	slices.SortFunc(list, func(a, b stored) int { return strings.Compare(a.Session, b.Session) })
	raw, err := json.Marshal(list)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(r.cfg.State), 0o700); err != nil {
		return err
	}
	return managerconf.WriteFileAtomic(r.cfg.State, raw, 0o600)
}

// record is s as State keeps it; r.mu is held.
func (s *companionSession) record() stored {
	row := s.row
	var unknown []string
	for id, d := range s.deliveries {
		if d.unknown {
			unknown = append(unknown, id)
		}
	}
	slices.Sort(unknown)
	return stored{ContextBinding: contextpolicy.Binding(row), Unknown: unknown, Session: row.SessionID, Thread: row.SourceThreadID, Launcher: row.Launcher, Cwd: row.Cwd,
		Title: row.Title, TitleSource: row.TitleSource, TitleManual: row.TitleManual, Mode: row.PermissionMode,
		Model: row.Model, Effort: row.Effort, Switch: row.PendingSwitch, Archived: row.Archived,
		LastStatus: harness.LastForegroundStatus(&row, s.turn != "" || s.recovery != nil), TurnError: row.TurnError, TurnInterrupted: row.TurnInterrupted, Turns: row.TurnReceipts(),
		ResumeOnSend: s.resumeOnSend, StartedAt: row.StartedAt(), UpdatedAt: row.UpdatedAt}
}

// resumedLocked is the session a resume of id continues: the one with that id, else the one running that thread.
func (r *Runtime) resumedLocked(id string) *companionSession {
	if s := r.sessions[id]; s != nil {
		return s
	}
	for _, s := range r.sessions {
		if !s.row.IsSubagent && s.row.SourceThreadID == id {
			return s
		}
	}
	return nil
}

// keepLocked writes State after a change it keeps (a title, an archive mark, the mode, model and effort, a switch for
// the next turn). The change stands either way: the next write that succeeds keeps it.
func (r *Runtime) keepLocked() {
	if err := r.saveLocked(); err != nil && r.cfg.Logf != nil {
		r.cfg.Logf("%s: write %s: %v", r.cfg.Dialect, r.cfg.State, err)
	}
}

// listedSession is a session as runtime.sessions lists it: its row, and the native thread its conversation is
// (codex_thread), so the node lists that thread once, as this session (node/runtimecodex.go). A thread another session
// spawned names none: its row's id is not one the node takes a thread for.
type listedSession struct {
	proto.SessionFields
	Thread string `json:"codex_thread,omitempty"`
}

func (s *companionSession) listed() listedSession {
	row := s.snapshot()
	listed := listedSession{SessionFields: row.WireFields()}
	if !row.IsSubagent {
		listed.Thread = row.SourceThreadID
	}
	return listed
}

// A mode staged for the next turn cannot authorize a tool in the active one.
func (s *companionSession) permissionMode() string {
	if s.turn != "" && s.turn == s.permissionTurn {
		return s.activePermission
	}
	return s.row.PermissionMode
}

func (s *companionSession) snapshot() proto.Session {
	row := s.row
	row.PermissionMode = s.permissionMode()
	row.Status = harness.PublishStatus(row.Status)
	row.SetForkSupport(row.SourceThreadID != "" && !row.IsSubagent && !row.Starting && !row.Archived &&
		s.turn == "" && row.Status != proto.StatusWorking && row.Status != proto.StatusBlocked)
	return row
}

// withThread calls on an app-server that has the session's thread: the one running it, else one of its launcher
// started for this call alone, without the session's tools (a thread loads into no app-server to be read or named). That
// one starts in the driver's own folder: the thread is in the launcher's records, and often outlives the session's
// folder (a finished task's worktree).
func (r *Runtime) withThread(ctx context.Context, s *companionSession, call func(*companion) error) error {
	r.mu.Lock()
	app, launcher := s.process, s.row.Launcher
	running := app != nil && s.row.Status != proto.StatusOffline
	r.mu.Unlock()
	if running {
		return call(app)
	}
	profile, err := r.profile(launcher)
	if err != nil {
		return err
	}
	if app, err = r.open(ctx, r.launch(profile, "", nil, ""), nil); err != nil {
		return err
	}
	defer app.close()
	return call(app)
}

// resumeInputThread reloads the saved conversation in its existing launcher process.
func (r *Runtime) resumeInputThread(ctx context.Context, s *companionSession, thread, mode string) error {
	r.mu.Lock()
	config, err := ThreadContextConfig(contextpolicy.Binding(s.row), "")
	cwd := s.row.Cwd
	r.mu.Unlock()
	if err != nil {
		return err
	}
	params := map[string]any{"threadId": thread, "excludeTurns": true}
	if len(config) > 0 {
		params["config"] = config
	}
	reply, err := s.process.openThread(ctx, "thread/resume", params, mode)
	if err != nil {
		return err
	}
	contextConfig := s.process.contextSource.ReadThreadContext(ctx, s.process.wire.Call, cmp.Or(reply.Thread.Cwd, cwd), config)
	r.mu.Lock()
	defer r.mu.Unlock()
	if reply.Thread.ID != thread || r.sessions[s.row.SessionID] != s || s.row.Archived ||
		s.row.Status == proto.StatusOffline || s.turn != "" || reply.Thread.Status == "active" {
		return errors.New("could not verify the original thread is available for a new turn")
	}
	s.threadPermission = reply.permission
	s.contextConfig = contextConfig
	contextConfig.Start(&s.row, thread, contextpolicy.Binding(s.row))
	return nil
}

// readStored fills a session State listed with its items from its thread, the first time they are read: no app-server
// that ran it is left to have them, and the thread's own row is not listed beside it.
func (r *Runtime) readStored(ctx context.Context, s *companionSession) error {
	r.mu.Lock()
	pending := s.stored
	r.mu.Unlock()
	if !pending {
		return nil // a running session's reads never wait on its operations
	}
	s.op.Lock()
	defer s.op.Unlock()
	r.mu.Lock()
	pending, thread := s.stored, s.row.SourceThreadID
	r.mu.Unlock()
	if !pending {
		return nil
	}
	return r.withThread(ctx, s, func(app *companion) error {
		turns, err := app.storedTurns(ctx, thread)
		if err != nil {
			return err
		}
		history := app.lockHistory(turns)
		unknown := app.restoreLocked(s, history)
		s.stored = false
		r.unlockAndSend()
		for _, item := range unknown {
			r.unhandled(s, "thread/turns/list", item.Type, "unknown_or_malformed_item")
		}
		return nil
	})
}

// storedTurns reads a thread's turns, loaded or not: page by page, or whole where the app-server has no pages.
func (p *companion) storedTurns(ctx context.Context, thread string) ([]nativeTurn, error) {
	turns, err := p.loadTurns(ctx, thread)
	var missing *RPCError
	if !errors.As(err, &missing) || missing.Code != -32601 {
		return turns, err
	}
	var reply threadReply
	err = p.wire.Call(ctx, "thread/read", map[string]any{"threadId": thread, "includeTurns": true}, &reply)
	return reply.Thread.Turns, err
}
