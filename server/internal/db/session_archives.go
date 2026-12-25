package db

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

const (
	sessionArchivesSetting = "sessions.archived"
	nativeArchivesSetting  = "sessions.archived.native"
)

// SessionArchive is the visibility generation and its last display summary.
type SessionArchive struct {
	Session          ArchiveSummary `json:"session"`
	Archived         bool           `json:"archived"`
	ExplicitRestore  bool           `json:"explicit_restore,omitempty"`
	ChangedAt        time.Time      `json:"changed_at"`
	ClosedAt         time.Time      `json:"closed_at,omitzero"`
	ForcedWaitStatus string         `json:"forced_wait_status,omitempty"`
}

// ArchiveSummary is the offline display and identity data retained by an archive.
type ArchiveSummary struct {
	MachineID, SessionID, Title                                         string
	Cwd, WorkspaceCwd, RepoRoot, Worktree, Branch                       string
	Agent, AgentLabel, AgentName, AgentSurface, Launcher, Model, Effort string
	SourceKind, SourceThreadID, SourceInstanceID                        string
	ParentThreadID, ParentSessionID, RootSessionID                      string
	StartedByPersona, IsSubagent, Terminal                              bool
	StopCause                                                           proto.StopCause
	UpdatedAt                                                           time.Time
	LastText                                                            string
	Aliases                                                             []string
}

func SummarizeArchive(s proto.Session) ArchiveSummary {
	a := ArchiveSummary{
		MachineID: s.MachineID, SessionID: s.SessionID, Title: s.Title,
		Cwd: s.Cwd, WorkspaceCwd: s.WorkspaceCwd, RepoRoot: s.RepoRoot, Worktree: s.Worktree, Branch: s.Branch,
		Agent: s.Agent, AgentLabel: s.AgentLabel, AgentName: s.AgentName, AgentSurface: s.AgentSurface,
		Launcher: s.Launcher, Model: s.Model, Effort: s.Effort, SourceKind: s.SourceKind,
		SourceThreadID: s.SourceThreadID, SourceInstanceID: s.SourceInstanceID, ParentThreadID: s.ParentThreadID,
		ParentSessionID: s.ParentSessionID, RootSessionID: s.RootSessionID, StartedByPersona: s.StartedByPersona,
		IsSubagent: s.IsSubagent, UpdatedAt: s.UpdatedAt, LastText: s.LastText, Aliases: s.Aliases(),
	}
	if s.Capabilities != nil {
		a.Terminal, a.StopCause = s.Capabilities.Terminal, s.Capabilities.StopCause
	}
	return a
}

func (a ArchiveSummary) OfflineSession() proto.Session {
	s := proto.Session{
		MachineID: a.MachineID, SessionID: a.SessionID, Title: a.Title,
		Cwd: a.Cwd, WorkspaceCwd: a.WorkspaceCwd, RepoRoot: a.RepoRoot, Worktree: a.Worktree, Branch: a.Branch,
		Agent: a.Agent, AgentLabel: a.AgentLabel, AgentName: a.AgentName, AgentSurface: a.AgentSurface,
		Launcher: a.Launcher, Model: a.Model, Effort: a.Effort, SourceKind: a.SourceKind,
		SourceThreadID: a.SourceThreadID, SourceInstanceID: a.SourceInstanceID, ParentThreadID: a.ParentThreadID,
		ParentSessionID: a.ParentSessionID, RootSessionID: a.RootSessionID, StartedByPersona: a.StartedByPersona,
		IsSubagent: a.IsSubagent, UpdatedAt: a.UpdatedAt, LastText: a.LastText,
		Status: proto.StatusOffline, State: proto.StateOffline,
		Capabilities: &proto.SessionCapabilities{Read: true, Terminal: a.Terminal, StopCause: a.StopCause},
	}
	s.SetAliases(a.Aliases)
	return s
}

const sessionArchiveColumns = `machine_id, session_id, archived, explicit_restore, changed_at, closed_at, forced_wait_status,
	title, cwd, workspace_cwd, repo_root, worktree, branch, agent,
	agent_label, agent_name, agent_surface, launcher, model, effort, source_kind,
	source_thread_id, source_instance_id, parent_thread_id, parent_session_id, root_session_id, stop_cause, started_by_persona,
	is_subagent, terminal, last_text, aliases, session_updated_at`

// Legacy timestamps may use variable precision or an offset. Preserve their full precision.
type archiveTime time.Time

func (t *archiveTime) Scan(value any) error {
	var raw sql.NullString
	if err := raw.Scan(value); err != nil {
		return err
	}
	if raw.String == "" {
		*t = archiveTime{}
		return nil
	}
	at, err := time.Parse(time.RFC3339Nano, raw.String)
	*t = archiveTime(at.UTC())
	return err
}

func archiveTimestamp(at time.Time) *time.Time {
	if at.IsZero() {
		return nil
	}
	return &at
}

func scanSessionArchive(row CollectableRow) (SessionArchive, error) {
	var a SessionArchive
	s := &a.Session
	var changed, closed, updated archiveTime
	var aliases json.RawMessage
	if err := row.Scan(&s.MachineID, &s.SessionID, &a.Archived, &a.ExplicitRestore, &changed, &closed, &a.ForcedWaitStatus,
		&s.Title, &s.Cwd, &s.WorkspaceCwd, &s.RepoRoot, &s.Worktree, &s.Branch,
		&s.Agent, &s.AgentLabel, &s.AgentName, &s.AgentSurface, &s.Launcher, &s.Model,
		&s.Effort, &s.SourceKind, &s.SourceThreadID, &s.SourceInstanceID, &s.ParentThreadID, &s.ParentSessionID,
		&s.RootSessionID, &s.StopCause, &s.StartedByPersona, &s.IsSubagent, &s.Terminal, &s.LastText,
		&aliases, &updated); err != nil {
		return a, err
	}
	a.ChangedAt, a.ClosedAt, s.UpdatedAt = time.Time(changed), time.Time(closed), time.Time(updated)
	if err := json.Unmarshal(aliases, &s.Aliases); err != nil {
		return a, err
	}
	return a, nil
}

func (d *DB) SessionArchives(ctx context.Context, machine string) ([]SessionArchive, error) {
	rows, err := d.Query(ctx, `SELECT `+sessionArchiveColumns+` FROM session_archives WHERE machine_id=$1 AND changed_at IS NOT NULL`, machine)
	if err != nil {
		return nil, err
	}
	return CollectRows(rows, scanSessionArchive)
}

func (d *DB) SessionArchive(ctx context.Context, machine, session string) (SessionArchive, bool, error) {
	a, err := scanSessionArchive(d.QueryRow(ctx, `SELECT `+sessionArchiveColumns+` FROM session_archives
		WHERE machine_id=$1 AND session_id=$2 AND changed_at IS NOT NULL`, machine, session))
	if errors.Is(err, ErrNoRows) {
		return a, false, nil
	}
	return a, err == nil, err
}

func (d *DB) PutSessionArchives(ctx context.Context, entries []SessionArchive, wish *NativeSessionArchive) error {
	return d.Transaction(ctx, func(tx *Tx) error {
		legacy := make(map[string]legacySessionArchive, len(entries))
		for _, a := range entries {
			s := a.Session
			if preview := []rune(s.LastText); len(preview) > 180 {
				s.LastText = string(preview[:180])
			}
			aliases := s.Aliases
			if aliases == nil {
				aliases = []string{}
			}
			if _, err := tx.Exec(ctx, `INSERT INTO session_archives (`+sessionArchiveColumns+`) VALUES (
				$1, $2, $3, $4, $5, $6, $7, $8, $9, $10,
	$11, $12, $13, $14, $15, $16, $17, $18, $19, $20,
	$21, $22, $23, $24, $25, $26, $27, $28, $29, $30,
	$31, $32, $33)
				ON CONFLICT (machine_id, session_id) DO UPDATE SET
				archived=excluded.archived, explicit_restore=excluded.explicit_restore, changed_at=excluded.changed_at,
	closed_at=excluded.closed_at, forced_wait_status=excluded.forced_wait_status, title=excluded.title,
	cwd=excluded.cwd, workspace_cwd=excluded.workspace_cwd, repo_root=excluded.repo_root,
	worktree=excluded.worktree, branch=excluded.branch, agent=excluded.agent,
	agent_label=excluded.agent_label, agent_name=excluded.agent_name, agent_surface=excluded.agent_surface,
	launcher=excluded.launcher, model=excluded.model, effort=excluded.effort,
	source_kind=excluded.source_kind, source_thread_id=excluded.source_thread_id, source_instance_id=excluded.source_instance_id,
	parent_thread_id=excluded.parent_thread_id, parent_session_id=excluded.parent_session_id, root_session_id=excluded.root_session_id,
	stop_cause=excluded.stop_cause, started_by_persona=excluded.started_by_persona, is_subagent=excluded.is_subagent,
	terminal=excluded.terminal, last_text=excluded.last_text, aliases=excluded.aliases,
	session_updated_at=excluded.session_updated_at`,
				s.MachineID, s.SessionID, a.Archived, a.ExplicitRestore, archiveTimestamp(a.ChangedAt), archiveTimestamp(a.ClosedAt), a.ForcedWaitStatus,
				s.Title, s.Cwd, s.WorkspaceCwd, s.RepoRoot, s.Worktree, s.Branch,
				s.Agent, s.AgentLabel, s.AgentName, s.AgentSurface, s.Launcher, s.Model,
				s.Effort, s.SourceKind, s.SourceThreadID, s.SourceInstanceID, s.ParentThreadID, s.ParentSessionID,
				s.RootSessionID, s.StopCause, s.StartedByPersona, s.IsSubagent, s.Terminal, s.LastText,
				aliases, archiveTimestamp(s.UpdatedAt)); err != nil {
				return err
			}
			legacy[archiveSettingID(s.MachineID, s.SessionID)] = legacySessionArchive{SessionArchive: a, Session: s.OfflineSession()}
		}
		if err := mirrorArchiveSetting(ctx, tx, sessionArchivesSetting, legacy); err != nil {
			return err
		}
		if wish != nil {
			return putNativeSessionArchive(ctx, tx, *wish)
		}
		return nil
	})
}

type legacySessionArchive struct {
	SessionArchive
	Session proto.Session `json:"session"`
}

type NativeArchiveOwner struct {
	Connected                                  time.Time
	Version, Agent, Source, Instance, Launcher string
	Present                                    bool
}

// NativeSessionArchive is the node-side result, with its retry and ownership fence.
type NativeSessionArchive struct {
	MachineID string              `json:"machine_id"`
	SessionID string              `json:"session_id"`
	Archived  bool                `json:"archived"`
	State     string              `json:"state"`
	Error     string              `json:"error,omitempty"`
	Via       string              `json:"via,omitempty"`
	At        time.Time           `json:"at,omitzero"`
	Tries     int                 `json:"tries,omitempty"`
	Blocked   *NativeArchiveOwner `json:"blocked,omitempty"`
	Legacy    bool                `json:"-"`
}

type NativeArchiveWork struct {
	NativeSessionArchive
	DesiredArchived bool
}

const nativeArchiveColumns = `machine_id, session_id, native_archived, native_state,
	native_error, native_via, native_updated_at, native_tries, native_blocked_owner, native_legacy`

func scanNativeArchive(row CollectableRow, desired ...*bool) (NativeSessionArchive, error) {
	var a NativeSessionArchive
	var at archiveTime
	var owner json.RawMessage
	fields := []any{&a.MachineID, &a.SessionID, &a.Archived, &a.State, &a.Error, &a.Via, &at, &a.Tries, &owner, &a.Legacy}
	for _, dst := range desired {
		fields = append(fields, dst)
	}
	if err := row.Scan(fields...); err != nil {
		return a, err
	}
	a.At = time.Time(at)
	if len(owner) != 0 {
		if err := json.Unmarshal(owner, &a.Blocked); err != nil {
			return a, err
		}
		if a.Blocked != nil {
			a.Blocked.Connected = a.Blocked.Connected.UTC()
		}
	}
	return a, nil
}

func (d *DB) NativeSessionArchive(ctx context.Context, machine, session string) (NativeSessionArchive, bool, error) {
	a, err := scanNativeArchive(d.QueryRow(ctx, `SELECT `+nativeArchiveColumns+` FROM session_archives
		WHERE machine_id=$1 AND session_id=$2 AND native_state <> ''`, machine, session))
	if errors.Is(err, ErrNoRows) {
		return a, false, nil
	}
	return a, err == nil, err
}

func (d *DB) NativeSessionArchives(ctx context.Context, machine string, sessions []string) ([]NativeSessionArchive, error) {
	rows, err := d.Query(ctx, `SELECT `+nativeArchiveColumns+` FROM session_archives
		WHERE machine_id=$1 AND session_id IN (SELECT value FROM json_each($2)) AND native_state <> ''`, machine, sessions)
	if err != nil {
		return nil, err
	}
	return CollectRows(rows, func(row CollectableRow) (NativeSessionArchive, error) {
		return scanNativeArchive(row)
	})
}

func (d *DB) NativeSessionArchiveWork(ctx context.Context, machine string) ([]NativeArchiveWork, error) {
	rows, err := d.Query(ctx, `SELECT `+nativeArchiveColumns+`, CASE WHEN changed_at IS NULL THEN native_archived ELSE archived END
		FROM session_archives WHERE machine_id=$1 AND native_state <> ''
		AND (native_state = 'pending' OR native_blocked_owner IS NOT NULL OR (changed_at IS NOT NULL AND archived <> native_archived))`, machine)
	if err != nil {
		return nil, err
	}
	return CollectRows(rows, func(row CollectableRow) (NativeArchiveWork, error) {
		var work NativeArchiveWork
		var err error
		work.NativeSessionArchive, err = scanNativeArchive(row, &work.DesiredArchived)
		return work, err
	})
}

func (d *DB) PutNativeSessionArchive(ctx context.Context, a NativeSessionArchive) error {
	return d.Transaction(ctx, func(tx *Tx) error {
		return putNativeSessionArchive(ctx, tx, a)
	})
}

func putNativeSessionArchive(ctx context.Context, tx *Tx, a NativeSessionArchive) error {
	var owner json.RawMessage
	if a.Blocked != nil {
		raw, err := json.Marshal(a.Blocked)
		if err != nil {
			return err
		}
		owner = raw
	}
	if _, err := tx.Exec(ctx, `INSERT INTO session_archives (`+nativeArchiveColumns+`)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10) ON CONFLICT (machine_id, session_id) DO UPDATE SET
			native_archived=excluded.native_archived, native_state=excluded.native_state, native_error=excluded.native_error,
			native_via=excluded.native_via, native_updated_at=excluded.native_updated_at, native_tries=excluded.native_tries,
			native_blocked_owner=excluded.native_blocked_owner, native_legacy=excluded.native_legacy`,
		a.MachineID, a.SessionID, a.Archived, a.State, a.Error, a.Via, archiveTimestamp(a.At), a.Tries, owner, a.Legacy); err != nil {
		return err
	}
	return mirrorArchiveSetting(ctx, tx, nativeArchivesSetting, map[string]NativeSessionArchive{archiveSettingID(a.MachineID, a.SessionID): a})
}

func archiveSettingID(machine, session string) string {
	key, _ := json.Marshal([2]string{machine, session})
	return string(key)
}

// Remove legacy settings mirrors after the rollback release window.
func mirrorArchiveSetting[T any](ctx context.Context, tx *Tx, key string, entries map[string]T) error {
	remove := make(map[string]any, len(entries))
	for id := range entries {
		remove[id] = nil
	}
	raw, err := marshalSetting(key, entries)
	if err != nil {
		return err
	}
	cleared, err := marshalSetting(key, remove)
	if err != nil {
		return err
	}
	// Clear replaced records first so optional fields removed by a new generation also disappear on rollback.
	_, err = tx.Exec(ctx, `INSERT INTO settings (key, value) VALUES ($1,$2)
		ON CONFLICT (key) DO UPDATE SET value=json(jsonb_patch(jsonb_patch(COALESCE(CASE WHEN json_type(settings.value) = 'object'
			THEN settings.value END, '{}'), $3), excluded.value)),
			updated_at=persona_now()`, key, raw, cleared)
	return err
}
