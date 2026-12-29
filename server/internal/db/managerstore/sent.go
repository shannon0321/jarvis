package managerstore

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// RecordEcho keeps the node's record of where a sent message landed (node/echo.go). A record of a found line is not
// replaced by one that still expects it (two notices can arrive out of order). A2A receipts can create their own
// records because the Manager sends them outside the app ledger.
func (d *Store) RecordEcho(ctx context.Context, id, machine string, echo json.RawMessage) error {
	if strings.HasPrefix(id, proto.A2ADeliveryPrefix) {
		var receipt struct {
			Session string               `json:"session_id"`
			Source  *proto.MessageSource `json:"source"`
		}
		if json.Unmarshal(echo, &receipt) == nil && receipt.Session != "" && receipt.Source != nil && receipt.Source.Kind == proto.SourceConversation {
			// Manager A2A deliveries skip the app send ledger. A trusted node's
			// receipt still has to be available when that node reconnects.
			_, err := d.Exec(ctx, `INSERT INTO sent_messages (client_msg_id, machine_id, session_id, state, echo)
				VALUES ($1, $2, $3, 'unknown', $4) ON CONFLICT (client_msg_id) DO UPDATE SET echo = EXCLUDED.echo
				WHERE sent_messages.machine_id = EXCLUDED.machine_id AND sent_messages.session_id = EXCLUDED.session_id
				AND (coalesce(sent_messages.echo->>'line', '') = '' OR coalesce(EXCLUDED.echo->>'line', '') <> '')`, id, machine, receipt.Session, echo)
			return err
		}
	}
	_, err := d.Exec(ctx, `UPDATE sent_messages SET echo = $3
		WHERE client_msg_id = $1 AND machine_id = $2
		AND (echo IS NULL OR echo->>'line' IS NULL OR echo->>'line' = '' OR coalesce(json($3)->>'line', '') <> '')`, id, machine, echo)
	return err
}

// Echoes are the machine's records from the last day, oldest first: what a node that started again is handed back.
func (d *Store) Echoes(ctx context.Context, machine string) ([]json.RawMessage, error) {
	rows, err := d.Query(ctx, `SELECT echo FROM sent_messages
		WHERE machine_id = $1 AND echo IS NOT NULL AND created_at > persona_shift(persona_now(), -86400) ORDER BY created_at`, machine)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []json.RawMessage
	for rows.Next() {
		var e json.RawMessage
		if err := rows.Scan(&e); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}
