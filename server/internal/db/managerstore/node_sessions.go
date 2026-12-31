package managerstore

import (
	"context"
	"encoding/json"
	"github.com/shannon0321/jarvis/server/internal/db"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// ---- node sessions ----

// NodeSession is what a node remembers about a session it started (see internal/node).
// Nodes of #3782 also wrote ultracode observations of sessions the user started, as
// rows without a launcher or directory; newer nodes ignore those rows when loading
// and write no rows for sessions they did not start (#5510).
type NodeSession struct {
	ModelSource      json.RawMessage `json:"model_source,omitempty"`
	CreationID       string          `json:"creation_id,omitempty"`
	Incarnation      string          `json:"incarnation,omitempty"`
	Model            string          `json:"model,omitempty"`
	ModelFingerprint string          `json:"model_fingerprint,omitempty"`
	ModelEffort      string          `json:"model_effort,omitempty"`
	Origin           string          `json:"origin,omitempty"`       // manager-recorded conversation source, for model-call authorization
	OriginKnown      bool            `json:"origin_known,omitempty"` // explicit manager decision; false on pre-upgrade records
	ConfigDir        string          `json:"config_dir,omitempty"`   // the assistant's explicit Claude profile
	Pane             string          `json:"pane,omitempty"`
	Launcher         string          `json:"launcher"`
	Cwd              string          `json:"cwd"`
	StartedAt        time.Time       `json:"started_at"`
	StopCause        proto.StopCause `json:"stop_cause,omitempty"`
	StopCauseAt      int64           `json:"stop_cause_at,omitempty"`
	Tasks            []string        `json:"tasks,omitempty"` // an assistant conversation's running background tasks
	// The permission mode / effort the app set on an assistant conversation (node/modes.go); kept with the model.
	AppMode   string `json:"app_mode,omitempty"`
	AppEffort string `json:"app_effort,omitempty"`
	// Requested initial Codex App settings still awaiting desktop readback before first-message delivery.
	DesktopPendingModel  string `json:"desktop_pending_model,omitempty"`
	DesktopPendingEffort string `json:"desktop_pending_effort,omitempty"`
	// Opaque node-owned process observation, not a preference for later starts.
	UltracodeProcess json.RawMessage `json:"ultracode_process,omitempty"`
	// Guest and GuestKind: a guest conversation's tools and kind (node/assistant_guest.go), kept with the model: every
	// process it runs in, a resume after the node started again too, has only those, and a meeting's room none of
	// the owner's Claude Code setup.
	Guest     []string `json:"guest,omitempty"`
	GuestKind string   `json:"guest_kind,omitempty"`
	// PendingSwitch: a switch to another launcher waiting for the next message (node/launcher_switch.go), opaque here
	// like UltracodeProcess, kept with the model so a node restart neither loses it nor carries it out by itself.
	PendingSwitch json.RawMessage `json:"pending_switch,omitempty"`
	// EngineHistory: the conversation's earlier stretches this session continues after a switch between Claude Code
	// and Codex (node/engine_switch.go), opaque here like PendingSwitch, kept with the model so the session list leaves
	// those sessions out after a node restart too.
	EngineHistory json.RawMessage `json:"engine_history,omitempty"`
	// PendingHandoff: a switch's handoff that waits for the next message to the session (its first one was held back
	// by a dialog, node/engine_switch.go), opaque here like EngineHistory, kept so a node restart does not lose it.
	PendingHandoff json.RawMessage `json:"pending_handoff,omitempty"`
	// ModelRecovery: the node's own model recovery has the conversation on another model or its chain was exhausted
	// (#7824). Opaque here like PendingSwitch; node-owned state, never a configured-model change.
	ModelRecovery json.RawMessage `json:"model_recovery,omitempty"`
	// IdleCompaction is the main chat's user-idle clock, actual context and attempt latch, owned by the node.
	IdleCompaction json.RawMessage `json:"idle_compaction,omitempty"`
	// AgyCheckpoint / RecoveryPending / RecoveryHookPending: the last agy CHECKPOINT step acted on and any pending
	// compaction recovery checkpoint (node/session_state.go); kept across manager restarts so checkpoints do not re-fire.
	AgyCheckpoint       int    `json:"agy_checkpoint,omitempty"`
	RecoveryPending     string `json:"recovery_pending,omitempty"`
	RecoveryHookPending bool   `json:"recovery_hook_pending,omitempty"`
	// FollowsSetting: a leader/supervisor conversation follows the main chat model setting (node/session_state.go).
	FollowsSetting bool `json:"follows_setting,omitempty"`
	// An empty start has not delivered its first message or rules.
	AwaitingFirstMessage bool `json:"awaiting_first_message,omitempty"`
	// EngineRuntime: the engine runtime (Paseo, Cindy) whose start wrote the record (node/session_state.go), kept with
	// the model: after a node restart too, an extension's resume of such an Agent its computer no longer lists is
	// checked against the record's directory (#10941).
	EngineRuntime string `json:"engine_runtime,omitempty"`
}

func (d *Store) PutNodeSession(ctx context.Context, machine, id string, s NodeSession) error {
	// The table needs a timestamp for retention, but a row stored without a start time
	// next to an ultracode observation returns without one: the node tells the rows
	// #3782 wrote for sessions the user started by that (node.observationOnly).
	unknownStart := s.StartedAt.IsZero() && len(s.UltracodeProcess) > 0
	if s.StartedAt.IsZero() {
		s.StartedAt = time.Now()
	}
	tasks := s.Tasks
	if tasks == nil {
		tasks = []string{}
	}
	guest, err := json.Marshal(s.Guest) // null for none
	if err != nil {
		return err
	}
	// SQL NULL for none: the key holds a JSON null.
	pendingSwitch, engineHistory, pendingHandoff := jsonOrNil(s.PendingSwitch), jsonOrNil(s.EngineHistory), jsonOrNil(s.PendingHandoff)
	modelRecovery := jsonOrNil(s.ModelRecovery)
	return d.Transaction(ctx, func(tx *db.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO node_sessions (machine_id, session_id, pane, launcher, cwd, started_at, tasks, updated_at, creation_id, incarnation)
		VALUES ($1, $2, $3, $4, $5, $6, $7, persona_now(), $8, $9)
		ON CONFLICT (machine_id, session_id) DO UPDATE SET pane = $3, launcher = $4, cwd = $5, started_at = $6, tasks = $7, updated_at = persona_now(),
		creation_id = CASE WHEN node_sessions.creation_id = '' THEN EXCLUDED.creation_id ELSE node_sessions.creation_id END,
		incarnation = CASE WHEN node_sessions.incarnation = '' THEN EXCLUDED.incarnation ELSE node_sessions.incarnation END`, machine, id, s.Pane, s.Launcher, s.Cwd, s.StartedAt, tasks, s.CreationID, s.Incarnation); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO settings (key, value, updated_at)
		VALUES ('node_model.' || $1 || '.' || $2,
		json_object('model', $3, 'model_fingerprint', $4, 'model_effort', $5,
			'app_mode', $6, 'app_effort', $7, 'ultracode_process', json($8),
			'started_at_unknown', json(CASE WHEN $9 THEN 'true' ELSE 'false' END), 'guest', json($10), 'guest_kind', $11, 'config_dir', $12,
			'pending_switch', json($13), 'engine_history', json($14), 'pending_handoff', json($15),
			'model_recovery', json($16), 'follows_setting', json(CASE WHEN $17 THEN 'true' ELSE 'false' END),
			'stop_cause', $18, 'stop_cause_at', $19,
			'awaiting_first_message', json(CASE WHEN $20 THEN 'true' ELSE 'false' END), 'idle_compaction', json($21), 'origin', $22,
			'origin_known', json(CASE WHEN $23 THEN 'true' ELSE 'false' END), 'engine_runtime', $24, 'model_source', json($25),
			'desktop_pending_model', $26, 'desktop_pending_effort', $27,
			'agy_checkpoint', $28, 'recovery_pending', $29, 'recovery_hook_pending', json(CASE WHEN $30 THEN 'true' ELSE 'false' END)), persona_now())
		ON CONFLICT (key) DO UPDATE SET value = CASE
			WHEN COALESCE((settings.value->>'stop_cause_at'), 0) > $19
				OR (COALESCE((settings.value->>'stop_cause_at'), 0) = $19
					AND settings.value->>'stop_cause' = 'user' AND $18 <> 'user')
			THEN json_patch(EXCLUDED.value, json_object('stop_cause', settings.value->'stop_cause',
				'stop_cause_at', settings.value->'stop_cause_at'))
			ELSE EXCLUDED.value END, updated_at = persona_now()`,
			machine, id, s.Model, s.ModelFingerprint, s.ModelEffort, s.AppMode, s.AppEffort,
			s.UltracodeProcess, unknownStart, string(guest), s.GuestKind, s.ConfigDir, pendingSwitch, engineHistory, pendingHandoff,
			modelRecovery, s.FollowsSetting, string(s.StopCause), s.StopCauseAt, s.AwaitingFirstMessage, jsonOrNil(s.IdleCompaction), s.Origin, s.OriginKnown,
			s.EngineRuntime, jsonOrNil(s.ModelSource), s.DesktopPendingModel, s.DesktopPendingEffort, s.AgyCheckpoint, s.RecoveryPending, s.RecoveryHookPending)
		return err
	})
}

// nodeSessionsSQL reads a machine's sessions from the last 60 days through node_sessions_started (0418), with the
// model settings PutNodeSession keeps beside each one.
// settings holds a node_model row for every session ever started, so the row is fetched per session through
// settings_pkey: a join on the computed key lets the planner hash all of settings instead. The jsonb comes back
// whole because extracting its fields in an outer SELECT repeats the subquery once per field.
const nodeSessionsSQL = `WITH cutoff(t) AS (SELECT persona_shift(persona_now(), -5.184e+06)),
		matched AS (
			SELECT machine_id, session_id, pane, launcher, cwd, started_at, tasks, creation_id, incarnation
			FROM node_sessions WHERE machine_id = $1 AND started_at > (SELECT t FROM cutoff)
			UNION ALL
			SELECT machine_id, session_id, pane, launcher, cwd, started_at, tasks, creation_id, incarnation
			FROM node_sessions WHERE machine_id = $1 AND creation_id <> '' AND started_at <= (SELECT t FROM cutoff)
		)
		SELECT n.session_id, n.pane, n.launcher, n.cwd, n.started_at, n.tasks, n.creation_id, n.incarnation,
			COALESCE((SELECT s.value FROM settings s WHERE s.key = 'node_model.' || n.machine_id || '.' || n.session_id), '{}')
		FROM matched n`

// nodeModel is the node_model.<machine>.<session> settings value PutNodeSession writes.
type nodeModel struct {
	Model                string          `json:"model"`
	ModelFingerprint     string          `json:"model_fingerprint"`
	ModelEffort          string          `json:"model_effort"`
	Origin               string          `json:"origin"`
	OriginKnown          bool            `json:"origin_known"`
	AppMode              string          `json:"app_mode"`
	AppEffort            string          `json:"app_effort"`
	DesktopPendingModel  string          `json:"desktop_pending_model"`
	DesktopPendingEffort string          `json:"desktop_pending_effort"`
	ConfigDir            string          `json:"config_dir"`
	ModelSource          json.RawMessage `json:"model_source"`
	// UltracodeProcess and StartedAtUnknown: the ultracode observation of the session's process, and a row stored
	// without a start time (see PutNodeSession).
	UltracodeProcess    json.RawMessage `json:"ultracode_process"`
	StartedAtUnknown    bool            `json:"started_at_unknown"`
	Guest               []string        `json:"guest"`
	GuestKind           string          `json:"guest_kind"`
	PendingSwitch       json.RawMessage `json:"pending_switch"`
	EngineHistory       json.RawMessage `json:"engine_history"`
	PendingHandoff      json.RawMessage `json:"pending_handoff"`
	ModelRecovery       json.RawMessage `json:"model_recovery"`
	IdleCompaction      json.RawMessage `json:"idle_compaction"`
	AgyCheckpoint       int             `json:"agy_checkpoint"`
	RecoveryPending     string          `json:"recovery_pending"`
	RecoveryHookPending bool            `json:"recovery_hook_pending"`
	FollowsSetting      bool            `json:"follows_setting"`
	StopCause           proto.StopCause `json:"stop_cause"`
	StopCauseAt         int64           `json:"stop_cause_at"`

	// Kept until the node confirms its first actual message was delivered.
	AwaitingFirstMessage bool `json:"awaiting_first_message"`
	// EngineRuntime: the engine runtime whose start wrote the record ("" for a terminal's, and for a row written before
	// it was kept).
	EngineRuntime string `json:"engine_runtime"`
}

// jsonOrNil is raw, or nil when it holds nothing (empty, or a JSON null).
func jsonOrNil(raw json.RawMessage) json.RawMessage {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	return raw
}

// NodeSessions returns a machine's sessions from the last 60 days.
func (d *Store) NodeSessions(ctx context.Context, machine string) (map[string]NodeSession, error) {
	rows, err := d.Query(ctx, nodeSessionsSQL, machine)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]NodeSession{}
	for rows.Next() {
		var id string
		var s NodeSession
		var raw []byte
		var m nodeModel
		if err := rows.Scan(&id, &s.Pane, &s.Launcher, &s.Cwd, &s.StartedAt, &s.Tasks, &s.CreationID, &s.Incarnation, &raw); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(raw, &m); err != nil {
			return nil, err
		}
		s.Model, s.ModelFingerprint, s.ModelEffort, s.AppMode, s.AppEffort = m.Model, m.ModelFingerprint, m.ModelEffort, m.AppMode, m.AppEffort
		s.DesktopPendingModel, s.DesktopPendingEffort = m.DesktopPendingModel, m.DesktopPendingEffort
		s.Origin = m.Origin
		s.OriginKnown = m.OriginKnown
		s.ModelSource = jsonOrNil(m.ModelSource)
		s.Guest, s.GuestKind = m.Guest, m.GuestKind
		s.ConfigDir = m.ConfigDir
		s.UltracodeProcess, s.PendingSwitch, s.EngineHistory = jsonOrNil(m.UltracodeProcess), jsonOrNil(m.PendingSwitch), jsonOrNil(m.EngineHistory)
		s.PendingHandoff = jsonOrNil(m.PendingHandoff)
		s.ModelRecovery = jsonOrNil(m.ModelRecovery)
		s.IdleCompaction = jsonOrNil(m.IdleCompaction)
		s.AgyCheckpoint = m.AgyCheckpoint
		s.RecoveryPending = m.RecoveryPending
		s.RecoveryHookPending = m.RecoveryHookPending
		s.FollowsSetting = m.FollowsSetting
		s.AwaitingFirstMessage = m.AwaitingFirstMessage
		s.EngineRuntime = m.EngineRuntime
		s.StopCause, s.StopCauseAt = m.StopCause, m.StopCauseAt
		if m.StartedAtUnknown {
			s.StartedAt = time.Time{}
		}
		out[id] = s
	}
	return out, rows.Err()
}
