package managerstore

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/shannon0321/jarvis/server/internal/db"
	"reflect"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

var ErrEntryNotFound = errors.New("ledger entry not found")
var ErrEntrySuperseded = errors.New("ledger entry already has a successor")

// AppendAssistantEntry serializes appends so at is an increasing, server-assigned
// timestamp. A reader cannot miss a backdated append behind its time cursor.
func (d *Store) AppendAssistantEntry(ctx context.Context, e proto.AssistantEntry) (proto.AssistantEntry, error) {
	NormalizeAssistantEntry(&e)
	if err := ValidateAssistantEntry(e); err != nil {
		return e, err
	}
	err := d.Transaction(ctx, func(tx *db.Tx) error {
		// Duplicate internal source IDs replay without appending another entry.
		var existing []byte
		err := tx.QueryRow(ctx, `SELECT body FROM assistant_entries WHERE id=$1`, e.ID).Scan(&existing)
		if err == nil {
			var previous proto.AssistantEntry
			if err := json.Unmarshal(existing, &previous); err != nil {
				return err
			}
			e.At = previous.At
			if !reflect.DeepEqual(e, previous) {
				return errors.New("entry id conflicts with immutable content")
			}
			e = previous
			return nil
		}
		if !errors.Is(err, db.ErrNoRows) {
			return err
		}
		if e.Supersedes != "" {
			var personal bool
			err := tx.QueryRow(ctx, `SELECT (body->'scope'->>'personal') FROM assistant_entries WHERE id=$1`, e.Supersedes).Scan(&personal)
			if errors.Is(err, db.ErrNoRows) {
				return ErrEntryNotFound
			}
			if err != nil {
				return err
			}
			// A successor must retain the personal-data access boundary.
			if personal && !e.Scope.Personal {
				return errors.New("a personal entry requires a personal successor")
			}
			var exists bool
			if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM assistant_entries WHERE supersedes=$1)`, e.Supersedes).Scan(&exists); err != nil {
				return err
			}
			if exists {
				return ErrEntrySuperseded
			}
		}
		if err := tx.QueryRow(ctx, `SELECT max(persona_now(),coalesce(persona_shift(MAX(at),0.000001),'')) FROM assistant_entries`).Scan(&e.At); err != nil {
			return err
		}
		e.At = e.At.UTC()
		b, err := json.Marshal(e)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO assistant_entries(id,at,supersedes,body) VALUES($1,$2,NULLIF($3,''),$4)`, e.ID, e.At, e.Supersedes, string(b))
		return err
	})
	return e, err
}

func (d *Store) AssistantEntry(ctx context.Context, id string) (proto.AssistantEntry, error) {
	var b []byte
	var e proto.AssistantEntry
	err := d.QueryRow(ctx, `SELECT body FROM assistant_entries WHERE id=$1`, id).Scan(&b)
	if errors.Is(err, db.ErrNoRows) {
		return e, ErrEntryNotFound
	}
	if err != nil {
		return e, err
	}
	err = json.Unmarshal(b, &e)
	return e, err
}

// ListAssistantEntries filters in SQL before limiting, including the caller's
// personal-data boundary. Status is derived; the original bytes stay intact.
func (d *Store) ListAssistantEntries(ctx context.Context, p proto.AssistantEntriesParams, personal bool) (proto.AssistantEntriesResult, error) {
	out := proto.AssistantEntriesResult{Entries: []proto.AssistantEntry{}, After: p.After}
	if err := ValidateAssistantEntriesParams(&p); err != nil {
		return out, err
	}
	c, _ := decodeAssistantEntriesCursor(p.After)
	filter := proto.AssistantEntryScopeFilter{}
	if p.Scope != nil {
		filter = *p.Scope
	}
	machines, _ := json.Marshal(filter.Machine)
	projects, _ := json.Marshal(filter.Project)
	// Use arrays, not JSON null, for the overlap predicates below.
	if filter.Machine == nil {
		machines = []byte(`[]`)
	}
	if filter.Project == nil {
		projects = []byte(`[]`)
	}
	now := time.Now().UTC()
	rows, err := d.Query(ctx, `WITH effective AS (
 SELECT e.*, CASE
 WHEN n.body->>'status'='wrong' THEN 'wrong'
 WHEN n.id IS NOT NULL THEN 'superseded'
 WHEN e.body->>'status'='wrong' THEN 'wrong'
 WHEN e.body->>'status'='superseded' THEN 'superseded'
 WHEN persona_time(nullif(e.body->>'expires_at','')) <= $1 THEN 'expired'
 ELSE 'active' END AS status
 FROM assistant_entries e LEFT JOIN assistant_entries n ON n.supersedes=e.id
 ) SELECT body, status FROM effective e WHERE
 ($2 OR NOT (body->'scope'->>'personal'))
 AND ($3='' OR body->>'by'=$3) AND ($4='' OR body->>'trust'=$4)
 AND (($5='' AND status<>'expired') OR $5='all' OR status=$5)
 AND ($6='' OR $6 IN (SELECT value FROM json_each(body, '$.tag')))
 AND ($7='' OR body->>'type'=$7)
 AND ($8='' OR body->'scope'->>'executor' IN ('any',$8))
 AND (json($9)='[]' OR body->'scope'->'machine'='[]' OR EXISTS(
 SELECT 1 FROM json_each($9) v WHERE v.value IN (SELECT value FROM json_each(body,'$.scope.machine'))))
 AND (json($10)='[]' OR body->'scope'->'project'='[]' OR EXISTS(
 SELECT 1 FROM json_each($10) v WHERE v.value IN (SELECT value FROM json_each(body,'$.scope.project'))))
 AND ($11 IS NULL OR (body->'scope'->>'personal')=$11)
 AND ($12 IS NULL OR (at,id)>($12,$13))
 ORDER BY at,id LIMIT $14`, now, personal, p.By, p.Trust, p.Status, p.Tag, p.Type, filter.Executor, string(machines), string(projects), filter.Personal, cursorTime(c), c.ID, p.Limit+1)
	if err != nil {
		return out, err
	}
	defer rows.Close()
	for rows.Next() {
		var b []byte
		var status string
		var e proto.AssistantEntry
		if err := rows.Scan(&b, &status); err != nil {
			return out, err
		}
		if err := json.Unmarshal(b, &e); err != nil {
			return out, err
		}
		e.Status = status
		out.Entries = append(out.Entries, e)
	}
	if err := rows.Err(); err != nil {
		return out, err
	}
	if len(out.Entries) > p.Limit {
		out.HasMore = true
		out.Entries = out.Entries[:p.Limit]
	}
	if len(out.Entries) > 0 {
		out.After = encodeAssistantEntriesCursor(out.Entries[len(out.Entries)-1])
	}
	return out, nil
}
func cursorTime(c assistantEntriesCursor) *time.Time {
	if c.At.IsZero() {
		return nil
	}
	return &c.At
}
