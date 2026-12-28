package sessions

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/modelhttp"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// State remembers which sessions Persona started and with which launcher. It lives in the hub's Postgres:
// Loaded with `state.load` when the node starts and written through with `state.put` events. A session in Sessions
// is Persona's (takesReport, close and decorate's StartedByPersona go by that): what the node only observes of the
// user's own sessions never goes in (ultracode.go keeps that in memory, #5510).
type State struct {
	// persistMu orders each snapshot and Sessions mutation with its persist callback. Acquire it before mu and release
	// it only after persist returns; neither n.mu nor mu is held across persist. Node recovery/ultracode writers take
	// their recoveryPersistMu / ultracodeState.persistMu before this lock (releasing n.mu after their own snapshots),
	// and switchShare.drain releases switchShare.mu before adoptSwitch takes it.
	clock     Clock
	persistMu sync.Mutex
	mu        sync.Mutex
	records   map[string]Record
	version   uint64
	versions  map[string]uint64
	persist   func(id string, v Record)
	// loading: the hub's copy has yet to come (Serve opens it before loadState runs, which closes it). Until then a
	// session missing from Sessions may still be Persona's. Nil once loaded.
	loading chan struct{}
}

type Record struct {
	ContextBinding *proto.LaunchBinding `json:"context_binding,omitempty"`
	ModelSource    modelhttp.Source     `json:"model_source,omitzero"`

	SegmentRetired   bool            `json:"segment_retired,omitempty"`
	SegmentOperation string          `json:"segment_operation,omitempty"`
	CreationID       string          `json:"creation_id,omitempty"`
	AgyConversation  string          `json:"agy_conversation,omitempty"`
	Incarnation      string          `json:"incarnation,omitempty"`
	Pane             string          `json:"pane,omitempty"`
	Launcher         string          `json:"launcher"`
	Model            string          `json:"model,omitempty"`
	ModelFingerprint string          `json:"model_fingerprint,omitempty"`
	ModelEffort      string          `json:"model_effort,omitempty"`
	ModelDriver      string          `json:"model_driver,omitempty"`
	ModelRevision    int             `json:"model_revision,omitempty"`
	TaskExecution    bool            `json:"task_execution,omitempty"` // the last Assistant input used strict scheduled execution
	Origin           string          `json:"origin,omitempty"`         // manager-recorded conversation source, for model-call authorization
	OriginKnown      bool            `json:"origin_known,omitempty"`   // manager explicitly decided origin; false on pre-upgrade records
	ConfigDir        string          `json:"config_dir,omitempty"`
	Cwd              string          `json:"cwd"`
	TaskID           string          `json:"task_id,omitempty"`
	WorkspaceID      string          `json:"workspace_id,omitempty"`
	WorkspaceLabel   string          `json:"workspace_label,omitempty"`
	IsMain           bool            `json:"is_main,omitempty"`
	StartedAt        time.Time       `json:"started_at"`
	StopCause        proto.StopCause `json:"stop_cause,omitempty"`
	StopCauseAt      int64           `json:"stop_cause_at,omitempty"`
	// ResumeRequired preserves the legacy Retire action without assigning it a stop cause.
	ResumeRequired bool `json:"resume_required,omitempty"`
	// RanAt: when a node last saw the Agent run (unix seconds, written at most every RunningWriteInterval). A session whose agent
	// ran until shortly before this node started and is gone now was stopped by the restart (interrupted.go, #11441).
	RanAt int64 `json:"ran_at,omitempty"`
	// AwaitingFirstMessage: an empty start reserved this conversation without sending
	// a model input. Runtime instructions and the idle state wait for actual delivery.
	AwaitingFirstMessage bool `json:"awaiting_first_message,omitempty"`
	// MainCompactWindow: the window the main conversation last ran with (modelExecution.MainCompactWindow), kept like
	// IsMain (the hub's copy keeps neither, so until the node restarts) for a start that carries no execution: a manual
	// compaction with no process running (assistant_compact.go).
	MainCompactWindow int `json:"main_compact_window,omitempty"`
	// AppMode / AppEffort: the permission mode and effort set on an assistant conversation (modes.go). AppMode
	// also retains a terminal Codex start constraint for later resumes. They
	// win over what its transcript recorded and outlive the node: an old "default" there no longer locks it in.
	// PlanThen: the mode this session, started in plan mode, goes on in once its plan is approved (planthen.go).
	PlanThen  string `json:"plan_then,omitempty"`
	AppMode   string `json:"app_mode,omitempty"`
	AppEffort string `json:"app_effort,omitempty"`
	// DesktopPendingModel / DesktopPendingEffort: requested initial Codex App settings still awaiting the owning
	// window's readback. They survive partial creation/restarts and must be confirmed before its first message.
	DesktopPendingModel  string `json:"desktop_pending_model,omitempty"`
	DesktopPendingEffort string `json:"desktop_pending_effort,omitempty"`
	// Tasks: the assistant conversation's background tasks and monitors running right now (node/assistant.go).
	Tasks []string `json:"tasks,omitempty"`
	// Compaction: the last compaction the user asked for (assistant_compact.go).
	Compaction *proto.Compaction `json:"compaction,omitempty"`
	// RecoveryPending survives restarts until an input carrying this checkpoint is delivered.
	// AgyCheckpoint: the step of the last agy CHECKPOINT this node acted on (agyCheckpointed).
	AgyCheckpoint       int    `json:"agy_checkpoint,omitempty"`
	RecoveryPending     string `json:"recovery_pending,omitempty"`
	RecoveryHookPending bool   `json:"recovery_hook_pending,omitempty"`
	CompactInstructions string `json:"compact_instructions,omitempty"`
	// Guest: a guest conversation's tools (assistant_guest.go): every process it runs in has no built-in tools and
	// only these of Persona's. Nil is an ordinary conversation.
	Guest []string `json:"guest,omitempty"`
	// GuestKind is a guest conversation's kind: "" for an extension's, guestMeeting for a meeting's room
	// (assistant_guest.go), whose every process loads none of the owner's Claude Code setup either.
	GuestKind string `json:"guest_kind,omitempty"`
	// Ultracode: what was last seen of ultracode in the process Persona runs this session in (ultracode.go). Written
	// by setUltracode only, which never makes a record for a session that has none.
	Ultracode *UltracodeRecord `json:"ultracode_process,omitempty"`
	// PendingSwitch: a switch to another launcher waiting for the next message (launcher_switch.go), kept with the
	// record so a node restart neither loses it nor carries it out without the message. Written by setPendingSwitch,
	// which never makes a record; cleared by the start that carries it out (which writes a new record).
	PendingSwitch *proto.PendingSwitch `json:"pending_switch,omitempty"`
	// ModelRecovery: the node's own bounded recovery has this protected conversation answering on another model, or
	// its chain was exhausted (#7824). Node-owned state, not a user preference: it never changes the configured model
	// and is cleared once the configured model runs again. Persisted so a node restart keeps the marker.
	ModelRecovery *proto.ModelRecovery `json:"model_recovery,omitempty"`
	// FollowsSetting marks a leader/supervisor conversation the manager sends with the main chat's model setting
	// (assistant/start.go). Together with IsMain it identifies the conversations the owner's recovery rule protects;
	// worker Agent conversations have neither flag.
	FollowsSetting bool `json:"follows_setting,omitempty"`
	// EngineHistory: the conversation's earlier stretches this session continues after a switch between Claude Code
	// and Codex (engine_switch.go, Session.engine_history), oldest first. Only the session running the conversation now
	// has it: the switch that moves the conversation on gives it to the next session and clears it here. A start that
	// resumes the session keeps it.
	EngineHistory []proto.EngineLeg `json:"engine_history,omitempty"`
	// PendingHandoff: the handoff of a switch to this session whose first message a dialog held back (engine_switch.go
	// startEngine): put in front of the next message sent to the session, then cleared (send.go).
	PendingHandoff *PendingHandoff `json:"pending_handoff,omitempty"`
}

// ReadLegacyState reads the pre-Postgres ~/.persona/sessions.json, if any.
// A corrupt legacy file is quarantined to path.corrupt and logged.
func ReadLegacyState(path string, logf func(string, ...any)) map[string]Record {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	if len(bytes.TrimSpace(b)) == 0 {
		return nil
	}
	var f struct {
		Sessions map[string]Record `json:"sessions"`
	}
	if err := json.Unmarshal(b, &f); err != nil {
		corruptPath := path + ".corrupt"
		_ = os.Rename(path, corruptPath)
		if logf != nil {
			logf("legacy sessions file %s is corrupt (quarantined to %s): %v", path, corruptPath, err)
		}
		return nil
	}
	return f.Sessions
}

func (s *State) bumpLocked(id string) {
	s.version++
	if s.versions == nil {
		s.versions = make(map[string]uint64)
	}
	s.versions[id] = s.version
}

// Merge adds sessions loaded from the hub without overwriting ones touched since the node started.
func (s *State) Merge(m map[string]Record) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, v := range m {
		if observationOnly(v) {
			continue // not Persona's, and what it says of the user's session is not kept either (observationOnly)
		}
		if _, ok := s.records[id]; !ok {
			s.records[id] = v
			s.bumpLocked(id)
		}
	}
}

// observationOnly: a record holding nothing but an ultracode observation, as a node of #3782 wrote for a session the
// user started. Persona's own records always have a directory and a launcher (checkStart fills both in), and the hub
// gives back a zero start time only for a record stored without one next to an ultracode observation
// (db.PutNodeSession's started_at_unknown). Such a record is dropped when loaded, observation and all: nothing would
// ever write it again (the user's sessions get no record), so a resume notice dismissed now, or a value of a process
// long gone, would come back from it with every node restart. What the node sees of the session from then on stays in
// memory, as for any session the user started.
func observationOnly(v Record) bool {
	return v.Ultracode != nil && v.StartedAt.IsZero() && v.Launcher == "" && v.Cwd == ""
}

// BeginLoad and EndLoad bracket loading the hub's copy.
func (s *State) BeginLoad() {
	s.mu.Lock()
	if s.loading == nil {
		s.loading = make(chan struct{})
	}
	s.mu.Unlock()
}

func (s *State) EndLoad() {
	s.mu.Lock()
	if s.loading != nil {
		close(s.loading)
		s.loading = nil
	}
	s.mu.Unlock()
}

func (s *State) IsLoading() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.loading != nil
}

// Loaded waits until the hub's copy is loaded (or failed to load: loadState gives up after 20 seconds).
func (s *State) Loaded(ctx context.Context) error {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	ch := s.loading
	s.mu.Unlock()
	if ch == nil {
		return nil
	}
	select {
	case <-ch:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Ultracode is the stored ultracode observation of a session Persona started.
func (s *State) Ultracode(id string) (UltracodeRecord, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.records[id]
	if !ok || v.Ultracode == nil {
		return UltracodeRecord{}, false
	}
	return *v.Ultracode, true
}

// SetUltracode changes the ultracode observation of a session Persona started and nothing else of its record, under
// the lock, so a copy read before another writer's change is never written back over it. A session without a record
// is not Persona's, or not loaded yet: nothing is written for it (false).
func (s *State) SetUltracode(id string, rec UltracodeRecord) bool {
	s.persistMu.Lock()
	defer s.persistMu.Unlock()
	s.mu.Lock()
	v, ok := s.records[id]
	if !ok {
		s.mu.Unlock()
		return false
	}
	v.Ultracode = &rec
	s.records[id] = v
	s.bumpLocked(id)
	persist := s.persist
	s.mu.Unlock()
	if persist != nil {
		persist(id, v)
	}
	return true
}

// SetPendingSwitch changes the pending launcher switch of a session Persona started (nil: none) and nothing else of its
// record, under the lock, as setUltracode does; false when the session has no record (not Persona's, or not loaded
// yet): nothing is written for it.
func (s *State) SetPendingSwitch(id string, ps *proto.PendingSwitch) bool {
	return s.Update(id, func(v *Record) bool {
		if v.PendingSwitch == nil && ps == nil {
			return false
		}
		if ps != nil {
			c := *ps
			ps = &c
		}
		v.PendingSwitch = ps
		return true
	})
}

// RestoreLaunch puts back what a start that failed to carry out a launcher switch wrote over (start writes a whole new
// record before the agent is up): the launcher, model, directory (and whose start it is), start time and plan mode of
// prev, the record as it was, with the rest as it is now (an ultracode observation made since stays), and no pending
// switch: a failed switch is dropped (launcher_switch.go). launcher is the one to put back when there was no record
// before (the start made one).
func (s *State) RestoreLaunch(id string, prev Record, had bool, launcher string) {
	s.persistMu.Lock()
	defer s.persistMu.Unlock()
	s.mu.Lock()
	v, ok := s.records[id]
	if !ok {
		s.mu.Unlock()
		return
	}
	if had {
		v.Launcher, v.Model, v.ModelFingerprint, v.ModelEffort = prev.Launcher, prev.Model, prev.ModelFingerprint, prev.ModelEffort
		v.ModelDriver, v.ModelRevision = prev.ModelDriver, prev.ModelRevision
		v.Cwd, v.StartedAt, v.PlanThen = prev.Cwd, prev.StartedAt, prev.PlanThen
	} else {
		v.Launcher, v.Model, v.ModelFingerprint = launcher, "", ""
	}
	v.PendingSwitch = nil
	s.records[id] = v
	s.bumpLocked(id)
	persist := s.persist
	s.mu.Unlock()
	if persist != nil {
		persist(id, v)
	}
}

// AdoptSwitch takes v, what a launcher switch carried out on another Node wrote of session id (switch_share.go), and
// writes it through this Node's hub: the fields the switch owns (launcher, model, directory, start time, plan mode,
// pane, pending switch, the conversation's earlier stretches and a handoff waiting
// for the next message) over this Node's record, the rest of it as this Node has it (an ultracode observation the new
// claude's hooks made on this connection); v whole when there is no record.
func (s *State) AdoptSwitch(id string, v Record) {
	s.persistMu.Lock()
	defer s.persistMu.Unlock()
	s.mu.Lock()
	if cur, ok := s.records[id]; ok {
		cur.ModelSource = v.ModelSource
		cur.Launcher, cur.Model, cur.ModelFingerprint, cur.ModelEffort = v.Launcher, v.Model, v.ModelFingerprint, v.ModelEffort
		cur.ModelDriver, cur.ModelRevision = v.ModelDriver, v.ModelRevision
		cur.Cwd, cur.StartedAt, cur.PlanThen, cur.Pane, cur.PendingSwitch = v.Cwd, v.StartedAt, v.PlanThen, v.Pane, v.PendingSwitch
		cur.EngineHistory, cur.PendingHandoff = v.EngineHistory, v.PendingHandoff // a switch to another engine (engine_switch.go)
		v = cur
	}
	s.records[id] = v
	s.bumpLocked(id)
	persist := s.persist
	s.mu.Unlock()
	if persist != nil {
		persist(id, v)
	}
}

// ConfirmModel changes the effective pair in the same persisted session record.
func (v *Record) ConfirmModel(driver, model, effort string, setEffort bool) bool {
	if model == "" {
		model = v.Model
	}
	if !setEffort {
		effort = v.ModelEffort
	}
	if v.ModelRevision > 0 && v.Model == model && v.ModelEffort == effort && v.ModelDriver == driver {
		return false
	}
	if v.Model != model {
		v.ModelFingerprint = ""
	}
	v.Model, v.ModelEffort, v.ModelDriver = model, effort, driver
	v.ModelRevision++
	return true
}

// Update changes session id's record with change under the lock and writes it through when change says it changed;
// false when the session has no record: nothing is written for it.
func (s *State) Update(id string, change func(v *Record) bool) bool {
	s.persistMu.Lock()
	defer s.persistMu.Unlock()
	s.mu.Lock()
	v, ok := s.records[id]
	if !ok {
		s.mu.Unlock()
		return false
	}
	if !change(&v) {
		s.mu.Unlock()
		return true
	}
	s.records[id] = v
	s.bumpLocked(id)
	persist := s.persist
	s.mu.Unlock()
	if persist != nil {
		persist(id, v)
	}
	return true
}

// PutBack puts session id's record back as it was (prev) before a start that did not come up wrote over it: a switch
// to the other engine resuming the conversation's earlier session (engine_switch.go). Without a record before (had
// false), the one the start made keeps no history and no switch: it names nothing the list would leave out.
func (s *State) PutBack(id string, prev Record, had bool) {
	if had {
		s.Put(id, prev)
		return
	}
	s.Update(id, func(v *Record) bool {
		if v.EngineHistory == nil && v.PendingSwitch == nil {
			return false
		}
		v.EngineHistory, v.PendingSwitch = nil, nil
		return true
	})
}

// SetEngineHistory sets the conversation's earlier stretches on session id's record (nil: none), when it has one.
func (s *State) SetEngineHistory(id string, legs []proto.EngineLeg) {
	s.Update(id, func(v *Record) bool {
		if proto.SameEngineHistory(v.EngineHistory, legs) {
			return false
		}
		v.EngineHistory = slices.Clone(legs)
		return true
	})
}

// EngineHistories are the records that carry earlier stretches, by session id (nil when none does): one look for a
// whole session list (sessions.go).
func (s *State) EngineHistories() map[string][]proto.EngineLeg {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out map[string][]proto.EngineLeg
	for id, v := range s.records {
		if len(v.EngineHistory) == 0 {
			continue
		}
		if out == nil {
			out = map[string][]proto.EngineLeg{}
		}
		out[id] = v.EngineHistory
	}
	return out
}

func (s *State) Get(id string) (Record, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.records[id]
	return v, ok
}

// GetVersioned returns id's record together with its monotonic per-session version under one lock acquisition.
func (s *State) GetVersioned(id string) (Record, uint64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.records[id]
	return v, s.versions[id], ok
}

// Panes returns the remembered pane of every session (herdr pane ids are not reused while the server lives).
func (s *State) Panes() map[string]string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := map[string]string{}
	for id, v := range s.records {
		if v.Pane != "" {
			out[v.Pane] = id
		}
	}
	return out
}

func (s *State) SetPane(id, pane string) {
	s.Update(id, func(v *Record) bool {
		if v.Pane == pane {
			return false
		}
		v.Pane = pane
		return true
	})
}

// ForgetPane takes pane off every record that names it (Node.forgetPane).
func (s *State) ForgetPane(pane string) {
	s.mu.Lock()
	var ids []string
	for id, v := range s.records {
		if v.Pane == pane {
			ids = append(ids, id)
		}
	}
	s.mu.Unlock()
	for _, id := range ids {
		s.Update(id, func(v *Record) bool {
			if v.Pane != pane {
				return false // bound to another pane since
			}
			v.Pane = ""
			return true
		})
	}
}

// Put reports only whether its persistence callback was invoked, not whether the
// one-way notification reached durable storage.
func (s *State) Put(id string, v Record) bool {
	s.persistMu.Lock()
	defer s.persistMu.Unlock()
	s.mu.Lock()
	if old, ok := s.records[id]; ok {
		if v.ModelRevision == 0 && v.Model == old.Model && v.ModelEffort == old.ModelEffort {
			v.ModelDriver, v.ModelRevision = old.ModelDriver, old.ModelRevision
		}
		v.SegmentRetired = old.SegmentRetired
		if old.SegmentOperation != "" {
			v.SegmentOperation = old.SegmentOperation
		}
		// Owned by state.update: a send's earlier copy must not erase a user's newer arrival.
		v.AgyConversation = cmp.Or(v.AgyConversation, old.AgyConversation)
		if old.CreationID != "" {
			v.CreationID, v.Incarnation = old.CreationID, old.Incarnation
		}
		if v.StopCauseAt == 0 && old.StopCauseAt != 0 {
			v.StopCauseAt = max(s.clock.Now().UnixNano(), old.StopCauseAt+1)
		}
		if v.RanAt == 0 {
			v.RanAt = old.RanAt // owned by recordRunning
		}
	}
	s.records[id] = v
	s.bumpLocked(id)
	persist := s.persist
	s.mu.Unlock()
	if persist != nil {
		persist(id, v)
		return true
	}
	return false
}

// UltracodeRecord is independent of effort in Claude Code 2.1.284 and later. Only the
// slash command changes it: neither launch flags nor settings carry a choice.
// The record is an observation of one process, never a preference for a resume.
// It is kept in the session's record only for a session Persona started; of the
// user's own sessions it stays in memory, so they never read as Persona's (#5510).
type UltracodeRecord struct {
	Since  time.Time  `json:"since"`
	Value  *bool      `json:"value,omitempty"`
	At     time.Time  `json:"at,omitempty"`
	LostAt *time.Time `json:"lost_at,omitempty"`
	// LostDismissed also cancels a delayed history scan after dismissal or reopening.
	LostDismissed bool `json:"lost_dismissed,omitempty"`
}

// PendingHandoff is a handoff of a switch to the other engine (Record.PendingHandoff when it waits for the next
// message): its text, the engines, the model it names and whether the session was resumed.
type PendingHandoff struct {
	Text    string `json:"text"`
	From    string `json:"from"`
	To      string `json:"to"`
	Model   string `json:"model,omitempty"`
	Resumed bool   `json:"resumed,omitempty"`
	// At is when the start that held its first message back began: a message the session got since (typed at the
	// computer, or one sent before whose arrival was not confirmed) went without it, or with it, and the handoff is
	// dropped then rather than put in front again (send.go).
	At time.Time `json:"at"`
}

func (s *State) Stopped(id string, cause proto.StopCause, requireResume ...bool) {
	s.Update(id, func(v *Record) bool {
		v.StopCause = cause
		v.StopCauseAt = max(s.clock.Now().UnixNano(), v.StopCauseAt+1)
		v.ResumeRequired = len(requireResume) > 0 && requireResume[0]
		return true
	})
}

func (s *State) RecordRunning(id string) {
	now := s.clock.Now()
	s.Update(id, func(v *Record) bool {
		changed := false
		if v.StopCause != proto.StopUnknown || v.ResumeRequired {
			v.StopCause = proto.StopUnknown
			v.ResumeRequired = false
			v.StopCauseAt = max(now.UnixNano(), v.StopCauseAt+1)
			changed = true
		}
		if now.Unix()-v.RanAt >= int64(RunningWriteInterval/time.Second) {
			v.RanAt = now.Unix()
			changed = true
		}
		return changed
	})
}

// RunningWriteInterval bounds durable writes from repeated observations of the same running agent.
const RunningWriteInterval = 5 * time.Minute

func (s *State) SetPersistence(persist func(string, Record)) {
	s.mu.Lock()
	s.persist = persist
	s.mu.Unlock()
}

// Records visits the current records under one read critical section. A visitor cannot mutate the store.
func (s *State) Records(yield func(string, Record) bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, record := range s.records {
		if !yield(id, record) {
			return
		}
	}
}

// Snapshot also returns the loading state from the same critical section.
func (s *State) Snapshot() (map[string]Record, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.records), s.loading != nil
}
