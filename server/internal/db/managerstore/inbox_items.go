package managerstore

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"github.com/shannon0321/jarvis/server/internal/db"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/pgjson"
)

// ---- inbox ----

const putInboxItemSQL = `INSERT INTO inbox_items (id, data, updated_at, done_at) VALUES ($1, $2, $3, $4)
	ON CONFLICT (id) DO UPDATE SET data = $2, updated_at = $3, done_at = $4`

// PutInboxItem stores one inbox item (the manager's inbox, assistant/inbox.go, owns the JSON). data is stored as json,
// the bytes as written (0471: every reader unmarshals them). It must still be valid JSON with no \u0000 in a string, as
// jsonb required: Postgres computes the source column from it, and that refuses the write.
func (d *Store) PutInboxItem(ctx context.Context, id string, data []byte, updatedAt time.Time, doneAt *time.Time) error {
	if err := checkInboxJSON(data); err != nil {
		return err
	}
	_, err := d.Exec(ctx, putInboxItemSQL, id, string(data), updatedAt, doneAt)
	return err
}

// InboxRow is one inbox item for PutInboxItems, with the ledger rows its new version is owed (InboxPlan).
type InboxRow struct {
	ID         string
	Data       []byte
	UpdatedAt  time.Time
	DoneAt     *time.Time
	Deliveries []InboxDelivery
}

// queueInboxRow writes an item and its ledger rows.
func queueInboxRow(b *db.Batch, r InboxRow) {
	b.Queue(putInboxItemSQL, r.ID, string(r.Data), r.UpdatedAt, r.DoneAt)
	queueInboxDeliveries(b, r.Deliveries)
}

// PutInboxItems stores inbox items and their ledger rows in one round trip and one transaction: when one fails none is
// stored.
func (d *Store) PutInboxItems(ctx context.Context, rows []InboxRow) error {
	if err := checkInboxRows(rows); err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}
	// A bare batch is only a pipeline of autocommit statements, so a connection failure midway can leave some
	// rows stored; the explicit transaction makes the all-or-nothing contract real.
	tx, err := d.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(context.WithoutCancel(ctx))
	var b db.Batch
	for _, r := range rows {
		queueInboxRow(&b, r)
	}
	if err := b.Run(ctx, tx); err != nil {
		return err
	}
	return tx.Commit(ctx)
}

// PutConversationInboxItems commits an assistant post only while its source
// conversation is available. The ledger's shared lock and the Inbox write use
// the same transaction and connection, including across overlapping managers.
// Previously committed derived rows are retained when their source is deleted.
func (d *Store) PutConversationInboxItems(ctx context.Context, machine, session string, rows []InboxRow) error {
	if err := checkInboxRows(rows); err != nil {
		return err
	}
	if len(rows) == 0 {
		return nil
	}
	return d.Transaction(ctx, func(tx *db.Tx) error {
		if err := conversationAvailableTx(ctx, tx, machine, session); err != nil {
			return err
		}
		var b db.Batch
		for _, row := range rows {
			queueInboxRow(&b, row)
		}
		return b.Run(ctx, tx)
	})
}

// deleteInboxSourceSQL finds a source's rows through inbox_items_source: source is the item's, kept by Postgres (0471),
// so the delete reads no document. data->>'source' read every row's JSON (the done ones kept as history included).
const deleteInboxSourceSQL = `DELETE FROM inbox_items WHERE id  IN (SELECT value FROM json_each($1)) OR source = $2 RETURNING id`

// The ledger rows of a forgotten source: those of its items, and those of items the history no longer holds. Every
// push's item is of source "http", while its rows name "http:<source>".
const deleteInboxSourceDeliveriesSQL = `DELETE FROM inbox_deliveries
	WHERE item_id IN (SELECT value FROM json_each($1)) OR source = $2 OR $2 = 'http' AND substr(source, 1, 5) = 'http:'`

// DeleteInboxSource removes a source's inbox items for good (the user deleted its data): ids (the items the manager
// holds) and every other row whose item has that source, the done ones kept as history included, with their ledger
// rows in the same transaction. It returns the ids of the items it deleted.
func (d *Store) DeleteInboxSource(ctx context.Context, source string, ids []string) ([]string, error) {
	var deleted []string
	err := d.Transaction(ctx, func(tx *db.Tx) error {
		rows, err := tx.Query(ctx, deleteInboxSourceSQL, ids, source)
		if err != nil {
			return err
		}
		if deleted, err = db.CollectRows(rows, db.RowTo[string]); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, deleteInboxSourceDeliveriesSQL, slices.Concat(ids, deleted), source)
		return err
	})
	return deleted, err
}

// PurgeInboxItems deletes the items done before doneBefore (the history kept is over) and says how many went.
func (d *Store) PurgeInboxItems(ctx context.Context, doneBefore time.Time) (int64, error) {
	tag, err := d.Exec(ctx, `DELETE FROM inbox_items WHERE done_at < $1`, doneBefore)
	return tag.RowsAffected(), err
}

// inboxItemsSQL has no ORDER BY: the manager keys what it loads by id, so the order was never used, and the sort cost
// the start read a Sort node over every row.
const inboxItemsSQL = `SELECT data FROM inbox_items WHERE done_at IS NULL OR done_at >= $1`

// InboxItems hands each open item, and each one done since doneSince, to each, in no particular order; older done
// items stay stored (as history, DoneInboxItems) until PurgeInboxItems. raw is the row's data in the driver's read
// buffer, valid only during that call: each copies what it keeps (json.Unmarshal does), so the rows are never all
// held as bytes at once. An error from each stops the read and is returned.
func (d *Store) InboxItems(ctx context.Context, doneSince time.Time, each func(raw []byte) error) error {
	rows, err := d.Query(ctx, inboxItemsSQL, doneSince)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var raw sql.RawBytes
		if err := rows.Scan(&raw); err != nil {
			return err
		}
		if err := each(raw); err != nil {
			return err
		}
	}
	return rows.Err()
}

// DoneInboxItemsByID returns the done items stored under ids (the history, whether the manager holds them or not); an
// id with no row, or an open one, has none.
func (d *Store) DoneInboxItemsByID(ctx context.Context, ids []string) ([][]byte, error) {
	rows, err := d.Query(ctx, `SELECT data FROM inbox_items WHERE id  IN (SELECT value FROM json_each($1)) AND done_at IS NOT NULL`, ids)
	if err != nil {
		return nil, err
	}
	return db.CollectRows(rows, db.RowTo[[]byte])
}

// InboxDoneQuery is one page of the done items (DoneInboxItems).
type InboxDoneQuery struct {
	// Before and BeforeID are where the page starts: the items done before Before, or at Before with an id below
	// BeforeID (the last item of the page before). Zero Before: from the newest.
	Before   time.Time
	BeforeID string
	Limit    int
	// Connectors includes the connectors' items (an item with a connector block, GitHub's…).
	Connectors bool
}

// The done items, newest first. The order and the cursor are (done_at, id), not done_at alone: a bulk action files
// many items at one instant, and a page ending among them would repeat or skip the rest. inbox_items_open is
// (done_at, id) (0471) and serves both: an index scan backwards from the cursor, in the page's order. data is json
// (0471), hence json_typeof; a build from before 0471 still runs its jsonb_typeof through the migration's shim.
const (
	doneInboxItemsSQL = `SELECT id, data, updated_at, done_at FROM inbox_items
	WHERE done_at IS NOT NULL AND ($1 OR json_type(data->'connector') IS NOT 'object')
	ORDER BY done_at DESC, id DESC LIMIT $2`
	doneInboxItemsBeforeSQL = `SELECT id, data, updated_at, done_at FROM inbox_items
	WHERE (done_at, id) < ($3, $4) AND ($1 OR json_type(data->'connector') IS NOT 'object')
	ORDER BY done_at DESC, id DESC LIMIT $2`
)

// InboxDay is how many done items one calendar day has (DoneInboxDays).
type InboxDay struct {
	Day   string `json:"day"` // YYYY-MM-DD in the zone asked for
	Count int    `json:"count"`
}

func checkInboxRows(rows []InboxRow) error {
	for _, row := range rows {
		if err := checkInboxJSON(row.Data); err != nil {
			return err
		}
	}
	return nil
}

func checkInboxJSON(data []byte) error {
	if bytes.Contains(data, []byte(`\u0000`)) {
		return pgjson.Check(data)
	}
	return nil
}

// ---- external HTTP inbox ingestion ----

// InboxHTTPIngest tracks idempotent external HTTP inbox pushes keyed by
// (source, external_id), along with any recorded main-conversation delivery.
type InboxHTTPIngest struct {
	Source        string
	ExternalID    string
	ItemID        string
	DeliverToMain bool
	MainStatus    string
	MainMachineID string
	MainSessionID string
	MainErrorCode string
	MainError     string
	OnceID        string
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

const selectInboxHTTPIngestSQL = `SELECT source, external_id, item_id, deliver_to_main, main_status,
	main_machine_id, main_session_id, main_error_code, main_error, once_id, created_at, updated_at
	FROM inbox_http_ingests WHERE source = $1 AND external_id = $2`

const insertInboxHTTPIngestSQL = `INSERT INTO inbox_http_ingests (
	source, external_id, item_id, deliver_to_main, main_status,
	main_machine_id, main_session_id, main_error_code, main_error, once_id, created_at, updated_at
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)`

const insertInboxItemIfAbsentSQL = `INSERT INTO inbox_items (id, data, updated_at, done_at) VALUES ($1, $2, $3, $4)
	ON CONFLICT (id) DO NOTHING`

// ClaimInboxHTTPIngest atomically records a new external HTTP inbox push and
// inserts its inbox_items row, and that row's ledger rows, in a single immediate
// write transaction. If (source, external_id) already exists, it returns the
// existing record with created=false and writes nothing.
func (d *Store) ClaimInboxHTTPIngest(ctx context.Context, rec InboxHTTPIngest, item InboxRow) (InboxHTTPIngest, bool, error) {
	if err := checkInboxJSON(item.Data); err != nil {
		return InboxHTTPIngest{}, false, err
	}
	var out InboxHTTPIngest
	var created bool
	err := d.Transaction(ctx, func(tx *db.Tx) error {
		existing, found, err := scanInboxHTTPIngest(tx.QueryRow(ctx, selectInboxHTTPIngestSQL, rec.Source, rec.ExternalID))
		if err != nil {
			return err
		}
		if found {
			out = existing
			created = false
			return nil
		}
		if err := admitInboxMain(ctx, tx, &rec, item.Deliveries); err != nil {
			return err
		}
		var b db.Batch
		b.Queue(insertInboxItemIfAbsentSQL, item.ID, string(item.Data), item.UpdatedAt, item.DoneAt)
		queueInboxDeliveries(&b, item.Deliveries)
		if err := b.Run(ctx, tx); err != nil {
			return err
		}
		deliverInt := 0
		if rec.DeliverToMain {
			deliverInt = 1
		}
		if _, err := tx.Exec(ctx, insertInboxHTTPIngestSQL,
			rec.Source, rec.ExternalID, rec.ItemID, deliverInt, rec.MainStatus,
			rec.MainMachineID, rec.MainSessionID, rec.MainErrorCode, rec.MainError,
			rec.OnceID, rec.CreatedAt, rec.UpdatedAt,
		); err != nil {
			return err
		}
		out = rec
		created = true
		return nil
	})
	return out, created, err
}

// UpdateInboxHTTPIngestMain persists the outcome of an opt-in main-conversation
// delivery for an already-claimed external HTTP inbox push.
func (d *Store) UpdateInboxHTTPIngestMain(ctx context.Context, source, externalID, status, machineID, sessionID, errCode, errMsg string, updatedAt time.Time) error {
	_, err := d.Exec(ctx, `UPDATE inbox_http_ingests
		SET main_status = $3, main_machine_id = $4, main_session_id = $5,
		    main_error_code = $6, main_error = $7, updated_at = $8
		WHERE source = $1 AND external_id = $2`,
		source, externalID, status, machineID, sessionID, errCode, errMsg, updatedAt)
	return err
}

func scanInboxHTTPIngest(row db.Row) (InboxHTTPIngest, bool, error) {
	var rec InboxHTTPIngest
	var deliverInt int
	err := row.Scan(
		&rec.Source, &rec.ExternalID, &rec.ItemID, &deliverInt, &rec.MainStatus,
		&rec.MainMachineID, &rec.MainSessionID, &rec.MainErrorCode, &rec.MainError,
		&rec.OnceID, &rec.CreatedAt, &rec.UpdatedAt,
	)
	if errors.Is(err, db.ErrNoRows) {
		return InboxHTTPIngest{}, false, nil
	}
	if err != nil {
		return InboxHTTPIngest{}, false, err
	}
	rec.DeliverToMain = deliverInt != 0
	return rec, true, nil
}
