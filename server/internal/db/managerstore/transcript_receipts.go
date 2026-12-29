package managerstore

import (
	"context"
	"encoding/json"
	"github.com/shannon0321/jarvis/server/internal/db"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// PutTranscriptReceipt freezes the first display snapshot. A retry or a later
// decision epoch cannot rewrite an already delivered answer.
func (d *Store) PutTranscriptReceipt(ctx context.Context, machine, session, id string, value proto.TranscriptReceipt) error {
	return d.Transaction(ctx, func(tx *db.Tx) error {
		return putTranscriptReceipt(ctx, tx, machine, session, id, value)
	})
}

func putTranscriptReceipt(ctx context.Context, tx *db.Tx, machine, session, id string, value proto.TranscriptReceipt) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO transcript_receipts(machine_id,session_id,receipt_id,snapshot)
 SELECT $1,$2,$3,$4 WHERE NOT EXISTS (SELECT 1 FROM settings,json_each(settings.value) j WHERE settings.key=$5 AND j.key=$6)
 ON CONFLICT DO NOTHING`, machine, session, id, string(raw), ConversationDeletionsKey, conversationDeletionKey(machine, session))
	return err
}

// TranscriptReceipts reads only the keys present on the requested page.
func (d *Store) TranscriptReceipts(ctx context.Context, machine, session string, ids []string) (map[string]proto.TranscriptReceipt, error) {
	keys, err := json.Marshal(ids)
	if err != nil {
		return nil, err
	}
	rows, err := d.Query(ctx, `SELECT receipt_id,snapshot FROM transcript_receipts WHERE machine_id=$1 AND session_id=$2 AND receipt_id IN (SELECT value FROM json_each($3))`, machine, session, string(keys))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[string]proto.TranscriptReceipt)
	for rows.Next() {
		var id, raw string
		if err := rows.Scan(&id, &raw); err != nil {
			return nil, err
		}
		var value proto.TranscriptReceipt
		if err := json.Unmarshal([]byte(raw), &value); err != nil {
			return nil, err
		}
		out[id] = value
	}
	return out, rows.Err()
}
