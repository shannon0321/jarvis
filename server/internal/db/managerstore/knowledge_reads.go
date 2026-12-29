package managerstore

import (
	"context"
	"errors"
	"github.com/shannon0321/jarvis/server/internal/db"
	"time"
)

// knowledgeReadsKept is how long a read counts, and what a session was told of the rules is kept.
const knowledgeReadsKept = 60 * 24 * time.Hour

// PutKnowledgeRead records that session on machine opened the knowledge page at at, and drops reads older than
// knowledgeReadsKept.
func (d *Store) PutKnowledgeRead(ctx context.Context, machine, session, page string, at time.Time) error {
	return d.Transaction(ctx, func(tx *db.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO knowledge_reads (machine_id, session_id, page, read_at) VALUES ($1, $2, $3, $4)
			ON CONFLICT (machine_id, session_id, page) DO UPDATE SET read_at = excluded.read_at`, machine, session, page, at); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM knowledge_reads WHERE read_at < $1`, at.Add(-knowledgeReadsKept))
		return err
	})
}

// KnowledgeTold is what session was told of the owner's rules; nil when nothing is kept.
func (d *Store) KnowledgeTold(ctx context.Context, session string) ([]byte, error) {
	var told string
	err := d.QueryRow(ctx, `SELECT told FROM knowledge_told WHERE session = $1`, session).Scan(&told)
	if errors.Is(err, db.ErrNoRows) {
		return nil, nil
	}
	return []byte(told), err
}

// PutKnowledgeTold keeps what session was told of the owner's rules at at, and drops what is older than
// knowledgeReadsKept.
func (d *Store) PutKnowledgeTold(ctx context.Context, session string, told []byte, at time.Time) error {
	return d.Transaction(ctx, func(tx *db.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO knowledge_told (session, told, told_at) VALUES ($1, $2, $3)
			ON CONFLICT (session) DO UPDATE SET told = excluded.told, told_at = excluded.told_at`, session, string(told), at); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM knowledge_told WHERE told_at < $1`, at.Add(-knowledgeReadsKept))
		return err
	})
}

// ownerWordsKept is how long what the owner typed is kept: a little over the week a quote is looked for in.
const ownerWordsKept = 8 * 24 * time.Hour

// PutOwnerWords keeps words the owner typed at at, and drops what is older than ownerWordsKept.
func (d *Store) PutOwnerWords(ctx context.Context, words string, at time.Time) error {
	return d.Transaction(ctx, func(tx *db.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO knowledge_owner_words (said_at, words) VALUES ($1, $2)`, at, words); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM knowledge_owner_words WHERE said_at < $1`, at.Add(-ownerWordsKept))
		return err
	})
}

// KnowledgeReadWithTold is one read from knowledge_reads paired with the session's stored knowledge_told JSON (if any).
type KnowledgeReadWithTold struct {
	MachineID string
	SessionID string
	Page      string
	ReadAt    time.Time
	Told      []byte
}

// KnowledgeReadsWithToldSince returns reads recorded at or after since paired with each session's knowledge_told record.
func (d *Store) KnowledgeReadsWithToldSince(ctx context.Context, since time.Time) ([]KnowledgeReadWithTold, error) {
	rows, err := d.Query(ctx, `SELECT r.machine_id, r.session_id, r.page, r.read_at, COALESCE(t.told, '')
		FROM knowledge_reads r
		LEFT JOIN knowledge_told t ON t.session = r.machine_id || '/' || r.session_id
		WHERE r.read_at >= $1
		ORDER BY r.read_at DESC, r.machine_id, r.session_id, r.page`, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []KnowledgeReadWithTold
	for rows.Next() {
		var row KnowledgeReadWithTold
		var told string
		if err := rows.Scan(&row.MachineID, &row.SessionID, &row.Page, &row.ReadAt, &told); err != nil {
			return nil, err
		}
		if told != "" {
			row.Told = []byte(told)
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// KnowledgeReadsBySession returns the knowledge page paths opened by session on machine, most recent first.
func (d *Store) KnowledgeReadsBySession(ctx context.Context, machine, session string) ([]string, error) {
	rows, err := d.Query(ctx, `SELECT page FROM knowledge_reads WHERE machine_id = $1 AND session_id = $2 ORDER BY read_at DESC, page ASC`, machine, session)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var page string
		if err := rows.Scan(&page); err != nil {
			return nil, err
		}
		out = append(out, page)
	}
	return out, rows.Err()
}

// OwnerWordsSince are the words the owner typed since, newest first.
func (d *Store) OwnerWordsSince(ctx context.Context, since time.Time) ([]string, error) {
	rows, err := d.Query(ctx, `SELECT words FROM knowledge_owner_words WHERE said_at >= $1 ORDER BY said_at DESC`, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var words string
		if err := rows.Scan(&words); err != nil {
			return nil, err
		}
		out = append(out, words)
	}
	return out, rows.Err()
}
