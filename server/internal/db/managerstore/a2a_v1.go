package managerstore

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/shannon0321/jarvis/server/internal/db"
	"strconv"
	"strings"
	"time"
)

// External A2A v1.0 (assistant/peera2a with internal/a2aengine): a peer's credentials, sealed, one per security
// scheme of its card and bound to the origin of the interface they are sent to; the artifacts its tasks produced;
// the reverse pull-lease and polling queues; and the engine's audit of every exchange (its shape, never its content).

// A2ACredential is one peer credential. SecretSealed and TokenSealed are sealed with the manager's secret key
// (sealedTables); Config holds what is not secret (the API key's place and name, a username, an OAuth token URL,
// client id and scopes).
type A2ACredential struct {
	PeerID          string
	SchemeID        string
	Kind            string
	InterfaceOrigin string
	Config          json.RawMessage
	SecretSealed    string
	TokenSealed     string
	TokenExpiresAt  *time.Time
	Fingerprint     string
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

const a2aCredentialColumns = `peer_id, scheme_id, kind, interface_origin, config_json, secret_sealed, token_sealed,
	token_expires_at, fingerprint, created_at, updated_at`

func scanA2ACredential(row db.Row) (A2ACredential, bool, error) {
	var c A2ACredential
	var config string
	err := row.Scan(&c.PeerID, &c.SchemeID, &c.Kind, &c.InterfaceOrigin, &config, &c.SecretSealed, &c.TokenSealed,
		&c.TokenExpiresAt, &c.Fingerprint, &c.CreatedAt, &c.UpdatedAt)
	if errors.Is(err, db.ErrNoRows) {
		return A2ACredential{}, false, nil
	}
	if err != nil {
		return A2ACredential{}, false, err
	}
	c.Config = json.RawMessage(config)
	return c, true, nil
}

// A2ACredentials lists a peer's credentials by scheme id.
func (d *Store) A2ACredentials(ctx context.Context, peerID string) ([]A2ACredential, error) {
	rows, err := d.Query(ctx, `SELECT `+a2aCredentialColumns+` FROM a2a_peer_credentials WHERE peer_id = $1
		ORDER BY scheme_id`, peerID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []A2ACredential{}
	for rows.Next() {
		c, _, err := scanA2ACredential(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// PutA2ACredential inserts or replaces one credential.
func (t *PeerA2ATx) PutA2ACredential(c A2ACredential) error {
	_, err := t.tx.Exec(t.ctx, `INSERT INTO a2a_peer_credentials (`+a2aCredentialColumns+`) VALUES ($1, $2, $3, $4, $5,
		$6, $7, $8, $9, $10, $11)
		ON CONFLICT (peer_id, scheme_id) DO UPDATE SET kind = excluded.kind, interface_origin = excluded.interface_origin,
			config_json = excluded.config_json, secret_sealed = excluded.secret_sealed, token_sealed = excluded.token_sealed,
			token_expires_at = excluded.token_expires_at, fingerprint = excluded.fingerprint, updated_at = excluded.updated_at`,
		c.PeerID, c.SchemeID, c.Kind, c.InterfaceOrigin, jsonText(c.Config, "{}"), c.SecretSealed, c.TokenSealed,
		c.TokenExpiresAt, c.Fingerprint, c.CreatedAt, c.UpdatedAt)
	return err
}

// SetA2ACredentialToken keeps the access token an OAuth credential got (sealed) and when it expires.
func (t *PeerA2ATx) SetA2ACredentialToken(peerID, schemeID, sealed string, expires time.Time, now time.Time) error {
	_, err := t.tx.Exec(t.ctx, `UPDATE a2a_peer_credentials SET token_sealed = $3, token_expires_at = $4, updated_at = $5
		WHERE peer_id = $1 AND scheme_id = $2`, peerID, schemeID, sealed, expires, now)
	return err
}

// DeleteA2ACredential removes one credential; all of a peer's when schemeID is "".
func (t *PeerA2ATx) DeleteA2ACredential(peerID, schemeID string) (bool, error) {
	query, args := `DELETE FROM a2a_peer_credentials WHERE peer_id = $1`, []any{peerID}
	if schemeID != "" {
		query, args = query+` AND scheme_id = $2`, append(args, schemeID)
	}
	tag, err := t.tx.Exec(t.ctx, query, args...)
	if err != nil {
		return false, err
	}
	return tag.RowsAffected() > 0, nil
}

// PeerArtifact is one artifact a delegated task produced (A2A Part JSON in Parts).
type PeerArtifact struct {
	TaskID      string
	ArtifactID  string
	Name        string
	Description string
	Parts       json.RawMessage
	Bytes       int
	UpdatedAt   time.Time
}

// PutArtifact inserts or replaces an artifact of a task.
func (t *PeerA2ATx) PutArtifact(a PeerArtifact) error {
	_, err := t.tx.Exec(t.ctx, `INSERT INTO external_a2a_artifacts (task_id, artifact_id, name, description, parts_json,
		bytes, updated_at) VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (task_id, artifact_id) DO UPDATE SET name = excluded.name, description = excluded.description,
			parts_json = excluded.parts_json, bytes = excluded.bytes, updated_at = excluded.updated_at`,
		a.TaskID, a.ArtifactID, a.Name, a.Description, jsonText(a.Parts, "[]"), a.Bytes, a.UpdatedAt)
	return err
}

// Artifact reads one artifact of a task inside the transaction.
func (t *PeerA2ATx) Artifact(taskID, artifactID string) (PeerArtifact, bool, error) {
	return scanPeerArtifact(t.tx.QueryRow(t.ctx, `SELECT task_id, artifact_id, name, description, parts_json, bytes,
		updated_at FROM external_a2a_artifacts WHERE task_id = $1 AND artifact_id = $2`, taskID, artifactID))
}

// ArtifactTotal is the bytes all of a task's artifacts hold.
func (t *PeerA2ATx) ArtifactTotal(taskID string) (int, error) {
	var n int
	err := t.tx.QueryRow(t.ctx, `SELECT coalesce(sum(bytes), 0) FROM external_a2a_artifacts WHERE task_id = $1`,
		taskID).Scan(&n)
	return n, err
}

func scanPeerArtifact(row db.Row) (PeerArtifact, bool, error) {
	var a PeerArtifact
	var parts string
	err := row.Scan(&a.TaskID, &a.ArtifactID, &a.Name, &a.Description, &parts, &a.Bytes, &a.UpdatedAt)
	if errors.Is(err, db.ErrNoRows) {
		return PeerArtifact{}, false, nil
	}
	if err != nil {
		return PeerArtifact{}, false, err
	}
	a.Parts = json.RawMessage(parts)
	return a, true, nil
}

// PeerTaskArtifacts lists a task's artifacts, oldest change first.
func (d *Store) PeerTaskArtifacts(ctx context.Context, taskID string) ([]PeerArtifact, error) {
	rows, err := d.Query(ctx, `SELECT task_id, artifact_id, name, description, parts_json, bytes, updated_at
		FROM external_a2a_artifacts WHERE task_id = $1 ORDER BY updated_at, artifact_id`, taskID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PeerArtifact{}
	for rows.Next() {
		a, _, err := scanPeerArtifact(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// PeerArtifactCounts counts the artifacts of the given tasks, by task id; tasks without one are absent.
func (d *Store) PeerArtifactCounts(ctx context.Context, ids []string) (map[string]int, error) {
	out := map[string]int{}
	for start := 0; start < len(ids); start += 400 {
		chunk := ids[start:min(start+400, len(ids))]
		marks := make([]string, len(chunk))
		args := make([]any, len(chunk))
		for i, id := range chunk {
			marks[i], args[i] = "$"+strconv.Itoa(i+1), id
		}
		rows, err := d.Query(ctx, `SELECT task_id, count(*) FROM external_a2a_artifacts WHERE task_id IN (`+
			strings.Join(marks, ", ")+`) GROUP BY task_id`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id string
			var n int
			if err := rows.Scan(&id, &n); err != nil {
				rows.Close()
				return nil, err
			}
			out[id] = n
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
	}
	return out, nil
}

// LeasableTasks lists, oldest first, the tasks of a reverse pull-lease peer an agent may pull now: waiting, not
// withdrawn, and held by no lease that is still running.
func (t *PeerA2ATx) LeasableTasks(peerID string, generation int64, now time.Time, limit int) ([]PeerTask, error) {
	return scanPeerTasks(t.tx.Query(t.ctx, `SELECT `+peerTaskColumns+` FROM external_a2a_tasks
		WHERE peer_id = $1 AND identity_generation = $4 AND binding = 'reverse-pull-lease' AND state = 'pending' AND cancel_requested = 0
			AND (lease_expires_at IS NULL OR lease_expires_at <= $2)
		ORDER BY created_at, id LIMIT $3`, peerID, now, limit, generation))
}

// PeerTasksLeaseLapsed lists the leased tasks whose lease ran out.
func (d *Store) PeerTasksLeaseLapsed(ctx context.Context, now time.Time, limit int) ([]PeerTask, error) {
	return scanPeerTasks(d.Query(ctx, `SELECT `+peerTaskColumns+` FROM external_a2a_tasks
		WHERE binding = 'reverse-pull-lease' AND state = 'accepted' AND lease_expires_at IS NOT NULL
			AND lease_expires_at <= $1
		ORDER BY lease_expires_at, id LIMIT $2`, now, limit))
}

// PeerTasksToPoll lists the standard A2A tasks an agent took whose next GetTask poll is due.
func (d *Store) PeerTasksToPoll(ctx context.Context, now time.Time, limit int) ([]PeerTask, error) {
	return scanPeerTasks(d.Query(ctx, `SELECT `+peerTaskColumns+` FROM external_a2a_tasks
		WHERE binding = 'standard-a2a-v1' AND state = 'accepted' AND next_attempt_at IS NOT NULL
			AND next_attempt_at <= $1
		ORDER BY next_attempt_at, id LIMIT $2`, now, limit))
}

// ActiveLeases counts the tasks of a peer held by a running lease.
func (d *Store) ActiveLeases(ctx context.Context, peerID string, now time.Time) (int, error) {
	var n int
	err := d.QueryRow(ctx, `SELECT count(*) FROM external_a2a_tasks WHERE peer_id = $1
		AND binding = 'reverse-pull-lease' AND state = 'accepted' AND lease_expires_at > $2`, peerID, now).Scan(&n)
	return n, err
}

// A2AAudit is one exchange the A2A engine carried or refused.
type A2AAudit struct {
	At         time.Time
	EnvelopeID string
	Binding    string
	TrustZone  string
	From       string
	To         string
	MessageID  string
	TaskID     string
	Parts      int
	Bytes      int
	Verdict    string
	Outcome    string
	Error      string
}

// AddA2AAudit appends one exchange to the audit.
func (d *Store) AddA2AAudit(ctx context.Context, a A2AAudit) error {
	_, err := d.Exec(ctx, `INSERT INTO a2a_audit (at, envelope_id, binding, trust_zone, from_addr, to_addr,
		message_id, task_id, parts, bytes, verdict, outcome, error) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11,
		$12, $13)`, a.At, a.EnvelopeID, a.Binding, a.TrustZone, a.From, a.To, a.MessageID, a.TaskID, a.Parts, a.Bytes,
		a.Verdict, a.Outcome, a.Error)
	return err
}

// A2AAudits lists the latest exchanges, newest first (at most limit, default 100).
func (d *Store) A2AAudits(ctx context.Context, limit int) ([]A2AAudit, error) {
	if limit <= 0 || limit > 500 {
		limit = 100
	}
	rows, err := d.Query(ctx, `SELECT at, envelope_id, binding, trust_zone, from_addr, to_addr, message_id, task_id,
		parts, bytes, verdict, outcome, error FROM a2a_audit ORDER BY seq DESC LIMIT $1`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []A2AAudit{}
	for rows.Next() {
		var a A2AAudit
		if err := rows.Scan(&a.At, &a.EnvelopeID, &a.Binding, &a.TrustZone, &a.From, &a.To, &a.MessageID, &a.TaskID,
			&a.Parts, &a.Bytes, &a.Verdict, &a.Outcome, &a.Error); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// PruneA2AAudit deletes the exchanges older than before.
func (d *Store) PruneA2AAudit(ctx context.Context, before time.Time) (int64, error) {
	tag, err := d.Exec(ctx, `DELETE FROM a2a_audit WHERE at < $1`, before)
	if err != nil {
		return 0, err
	}
	return tag.RowsAffected(), nil
}
