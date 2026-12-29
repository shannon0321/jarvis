package managerstore

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/shannon0321/jarvis/server/internal/db"
	"slices"

	"github.com/shannon0321/jarvis/server/internal/conversationlog"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

var ErrConversationHistoryChanged = conversationlog.ErrConversationHistoryChanged

// ConversationHistory is durable source coverage, separate from payload completeness.
// TailSeq is nil until a runtime page proves the current end (including an empty history).
type ConversationHistory = conversationlog.ConversationHistory

// ConversationPage is an unfolded source page. ExpectedHistory is a compare-and-swap
// fence read before fetching: a late fetch cannot resurrect an abandoned generation.
type ConversationPage = conversationlog.ConversationPage

func (d *Store) ConversationHistory(ctx context.Context, machine, session string) (*ConversationHistory, error) {
	var h ConversationHistory
	var coverage []byte
	var summary []byte
	err := d.QueryRow(ctx, `SELECT machine_id,session_id,history,revision,coverage,tail_seq,summary,summary_known
		FROM conversation_histories WHERE machine_id=$1 AND session_id=$2`, machine, session).
		Scan(&h.MachineID, &h.SessionID, &h.History, &h.Revision, &coverage, &h.TailSeq, &summary, &h.SummaryKnown)
	if errors.Is(err, db.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	h.Summary = string(summary)
	err = json.Unmarshal(coverage, &h.Coverage)
	return &h, err
}

// PutConversationPage atomically stores bounded items and coverage, fencing both
// concurrent deletion and generation replacement across manager processes.
func (d *Store) PutConversationPage(ctx context.Context, p ConversationPage) error {
	if p.MachineID == "" || p.SessionID == "" || len(p.History) > 512 || p.FromSeq < 0 || p.ThroughSeq < p.FromSeq {
		return errors.New("invalid conversation page")
	}
	b := &db.Batch{}
	positions := map[int]int{}
	var hasCompact, itemsChanged, compactChanged bool
	changed := func(tag db.Result) error {
		itemsChanged = itemsChanged || tag.RowsAffected() != 0
		return nil
	}
	changedCompact := func(tag db.Result) error {
		compactChanged = compactChanged || tag.RowsAffected() != 0
		return changed(tag)
	}
	for _, it := range p.Items {
		if it.Seq <= p.FromSeq || it.Seq > p.ThroughSeq || it.Fold != nil {
			return errors.New("conversation page contains an out-of-range or folded item")
		}
		row, raw, err := conversationlog.EncodeBound(it)
		if err != nil {
			return err
		}
		q := b.Queue(`INSERT INTO conversation_items(machine_id,session_id,item_id,seq,payload,complete,source_bytes,position)
			VALUES($1,$2,$3,$4,$5,$6,$7,$8) ON CONFLICT(machine_id,session_id,item_id) DO UPDATE
			SET seq=EXCLUDED.seq,payload=EXCLUDED.payload,complete=EXCLUDED.complete,source_bytes=EXCLUDED.source_bytes,
			    position=EXCLUDED.position
			WHERE (NOT conversation_items.complete OR EXCLUDED.complete)
			AND (conversation_items.seq,conversation_items.payload,conversation_items.complete,conversation_items.source_bytes,conversation_items.position)
			    IS NOT (EXCLUDED.seq,EXCLUDED.payload,EXCLUDED.complete,EXCLUDED.source_bytes,EXCLUDED.position)`,
			p.MachineID, p.SessionID, row.Item.ID, row.Item.Seq, raw, row.Complete, row.SourceBytes, positions[row.Item.Seq])
		positions[row.Item.Seq]++
		if row.Item.Compact != nil {
			hasCompact = true
			q.Exec(changedCompact)
		} else {
			q.Exec(changed)
		}
	}
	if p.History != "" {
		if err := queueTurnTelemetry(b, p.MachineID, p.SessionID, p.History, conversationlog.ProjectTurnTelemetry(p.Items, false)); err != nil {
			return err
		}
	}
	return d.Transaction(ctx, func(tx *db.Tx) error {
		if err := conversationAvailableTx(ctx, tx, p.MachineID, p.SessionID); err != nil {
			return err
		}
		inserted, err := tx.Exec(ctx, `INSERT INTO conversation_histories(machine_id,session_id)
			VALUES($1,$2) ON CONFLICT DO NOTHING`, p.MachineID, p.SessionID)
		if err != nil {
			return err
		}
		var old string
		var revision int64
		var coverage []byte
		var tail *int
		if err := tx.QueryRow(ctx, `SELECT history,revision,coverage,tail_seq FROM conversation_histories
			WHERE machine_id=$1 AND session_id=$2`, p.MachineID, p.SessionID).
			Scan(&old, &revision, &coverage, &tail); err != nil {
			return err
		}
		if old != p.ExpectedHistory {
			return ErrConversationHistoryChanged
		}
		var ranges []conversationlog.Range
		if err := json.Unmarshal(coverage, &ranges); err != nil {
			return err
		}
		if old != p.History {
			if p.FromSeq != 0 && inserted.RowsAffected() == 0 {
				return ErrConversationHistoryChanged // fetch the replacement from its beginning
			}
			if _, err := tx.Exec(ctx, `DELETE FROM conversation_items WHERE machine_id=$1 AND session_id=$2`, p.MachineID, p.SessionID); err != nil {
				return err
			}
			ranges, tail = nil, nil
		} else if p.Revision != 0 && revision != 0 && p.Revision < revision {
			return ErrConversationHistoryChanged
		}
		if p.Revision != 0 && revision != p.Revision {
			tail = nil // the old end is no proof of the new end
		}
		ranges = conversationlog.MergeRanges(ranges, conversationlog.Range{From: p.FromSeq, Through: p.ThroughSeq})
		if len(ranges) > 128 {
			return errors.New("too many disjoint conversation ranges; synchronize the missing prefix")
		}
		if p.Tail {
			end := p.ThroughSeq
			tail = &end
		}
		if err := b.Run(ctx, tx); err != nil {
			return err
		}
		raw, err := json.Marshal(ranges)
		if err != nil {
			return err
		}
		resetSummary := old != p.History || hasCompact && (revision != p.Revision || compactChanged)
		_, err = tx.Exec(ctx, `UPDATE conversation_histories
			SET history=$3,revision=$4,coverage=$5,tail_seq=$6,updated_at=persona_now(),
			    summary=CASE WHEN $7 THEN X'' ELSE summary END,summary_known=summary_known AND NOT $7
			WHERE machine_id=$1 AND session_id=$2 AND
			    ($8 OR (history,revision,coverage,tail_seq) IS NOT ($3,$4,$5,$6)
			     OR ($7 AND (summary_known OR length(summary)<>0)))`,
			p.MachineID, p.SessionID, p.History, p.Revision, string(raw), tail, resetSummary, itemsChanged)
		return err
	})
}

// ConversationItems returns bounded ordered rows of the expected generation.
// A changed generation is an error, never a mixture of old and new items.
func (d *Store) ConversationItems(ctx context.Context, machine, session, history string, after, through, limit int, newest bool) ([]conversationlog.Item, error) {
	rows, _, err := d.conversationItems(ctx, machine, session, history, after, through, limit, newest, 0, nil)
	return rows, err
}

// ConversationExchangeItems counts visible exchanges in the same snapshot as
// their payloads. A persisted classification can be stale in either direction.
func (d *Store) ConversationExchangeItems(ctx context.Context, machine, session, history string, after, through, limit, turns int, boundary func(proto.Item) bool) ([]conversationlog.Item, int, error) {
	return d.conversationItems(ctx, machine, session, history, after, through, limit, true, turns, boundary)
}

func (d *Store) conversationItems(ctx context.Context, machine, session, history string, after, through, limit int, newest bool, turns int, boundary func(proto.Item) bool) ([]conversationlog.Item, int, error) {
	if limit <= 0 || limit > 10000 {
		return nil, 0, errors.New("conversation item limit must be between 1 and 10000")
	}
	// Walk the sequence index in either direction. Stop before decoding the
	// next line, even if the budget ran out in the middle of a block group.
	order := "seq,position,item_id"
	if newest {
		order = "seq DESC,position DESC,item_id DESC"
	}
	var out []conversationlog.Item
	seen := 0
	err := d.ReadTransaction(ctx, func(tx *db.Tx) error {
		var current string
		if err := tx.QueryRow(ctx, `SELECT history FROM conversation_histories WHERE machine_id=$1 AND session_id=$2`, machine, session).Scan(&current); err != nil {
			return err
		}
		if current != history {
			return ErrConversationHistoryChanged
		}
		rows, err := tx.Query(ctx, `SELECT seq,payload,complete,source_bytes FROM conversation_items
			WHERE machine_id=$1 AND session_id=$2 AND seq>$3 AND seq<=$4 ORDER BY `+order, machine, session, after, through)
		if err != nil {
			return err
		}
		defer rows.Close()
		var last, exchange int
		for rows.Next() {
			var row conversationlog.Item
			var raw []byte
			var seq int
			if err := rows.Scan(&seq, &raw, &row.Complete, &row.SourceBytes); err != nil {
				return err
			}
			if seq != last && (len(out) >= limit || turns > 0 && seen >= turns) {
				break
			}
			if err := json.Unmarshal(raw, &row.Item); err != nil {
				return err
			}
			if turns > 0 && seq != exchange && boundary(row.Item) {
				exchange = seq
				seen++
			}
			out = append(out, row)
			last = seq
		}
		return rows.Err()
	})
	if newest {
		slices.Reverse(out)
	}
	return out, seen, err
}

func dropConversationHistoryTx(ctx context.Context, tx *db.Tx, machine, session string) error {
	if _, err := tx.Exec(ctx, `DELETE FROM conversation_turn_telemetry WHERE machine_id=$1 AND session_id=$2`, machine, session); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, `DELETE FROM conversation_histories WHERE machine_id=$1 AND session_id=$2`, machine, session)
	return err
}

// PutConversationSummary checkpoints the source engine's compaction result, without
// calling a model. Both generation and revision must still match the source read.
func (d *Store) PutConversationSummary(ctx context.Context, machine, session, history string, revision int64, summary string) error {
	if len(summary) > conversationlog.MaxItemBytes {
		return errors.New("conversation summary exceeds item limit")
	}
	return d.Transaction(ctx, func(tx *db.Tx) error {
		if err := conversationAvailableTx(ctx, tx, machine, session); err != nil {
			return err
		}
		tag, err := tx.Exec(ctx, `UPDATE conversation_histories SET summary=$5,summary_known=true
			WHERE machine_id=$1 AND session_id=$2 AND history=$3 AND revision=$4`, machine, session, history, revision, []byte(summary))
		if err == nil && tag.RowsAffected() != 1 {
			return ErrConversationHistoryChanged
		}
		return err
	})
}

func (d *Store) ConversationItem(ctx context.Context, machine, session, history, id string) (*conversationlog.Item, error) {
	var row conversationlog.Item
	var raw []byte
	err := d.QueryRow(ctx, `SELECT i.payload,i.complete,i.source_bytes FROM conversation_items i
		JOIN conversation_histories h USING(machine_id,session_id)
		WHERE i.machine_id=$1 AND i.session_id=$2 AND h.history=$3 AND i.item_id=$4`, machine, session, history, id).
		Scan(&raw, &row.Complete, &row.SourceBytes)
	if errors.Is(err, db.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	err = json.Unmarshal(raw, &row.Item)
	return &row, err
}

func (d *Store) PutTurnTelemetry(ctx context.Context, machine, session, history string, records []conversationlog.TurnTelemetryRecord) error {
	if machine == "" || session == "" || history == "" || len(history) > 512 {
		return errors.New("invalid turn telemetry history")
	}
	b := &db.Batch{}
	if err := queueTurnTelemetry(b, machine, session, history, records); err != nil {
		return err
	}
	return d.Transaction(ctx, func(tx *db.Tx) error {
		if err := conversationAvailableTx(ctx, tx, machine, session); err != nil {
			return err
		}
		return b.Run(ctx, tx)
	})
}

func queueTurnTelemetry(b *db.Batch, machine, session, history string, records []conversationlog.TurnTelemetryRecord) error {
	for _, r := range records {
		if r.InputID == "" || len(r.InputID) > 512 || r.InputSeq <= 0 || r.ThroughSeq < r.InputSeq {
			return errors.New("invalid turn telemetry position")
		}
		quality := 0
		if r.Telemetry.WallSource == "native" {
			quality += 4
		}
		for _, known := range []*int64{r.Telemetry.InputTokens, r.Telemetry.CachedTokens, r.Telemetry.OutputTokens} {
			if known != nil {
				quality++
			}
		}
		payload, err := json.Marshal(r.Telemetry)
		if err != nil {
			return err
		}
		b.Queue(`INSERT INTO conversation_turn_telemetry(machine_id,session_id,history,input_id,input_seq,through_seq,quality,payload)
			VALUES($1,$2,$3,$4,$5,$6,$7,$8)
			ON CONFLICT(machine_id,session_id,history,input_seq,input_id) DO UPDATE
			SET through_seq=excluded.through_seq,quality=excluded.quality,payload=excluded.payload
			WHERE (excluded.through_seq,excluded.quality) >= (conversation_turn_telemetry.through_seq,conversation_turn_telemetry.quality)
			AND (excluded.through_seq,excluded.quality,excluded.payload) IS NOT
			    (conversation_turn_telemetry.through_seq,conversation_turn_telemetry.quality,conversation_turn_telemetry.payload)`,
			machine, session, history, r.InputID, r.InputSeq, r.ThroughSeq, quality, string(payload))
	}
	return nil
}

func (d *Store) TurnTelemetry(ctx context.Context, machine, session, history string, from, to int) ([]conversationlog.TurnTelemetryRecord, error) {
	rows, err := d.Query(ctx, `SELECT input_id,input_seq,through_seq,payload FROM conversation_turn_telemetry
		WHERE machine_id=$1 AND session_id=$2 AND history=$3 AND input_seq BETWEEN $4 AND $5`, machine, session, history, from, to)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var records []conversationlog.TurnTelemetryRecord
	for rows.Next() {
		var record conversationlog.TurnTelemetryRecord
		var payload string
		if err := rows.Scan(&record.InputID, &record.InputSeq, &record.ThroughSeq, &payload); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(payload), &record.Telemetry); err != nil {
			return nil, err
		}
		records = append(records, record)
	}
	return records, rows.Err()
}
