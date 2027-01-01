package roomstore

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db"
)

const (
	sideKey  = "rooms.side" // the setting that keeps this side's id
	cardGone = assistantwire.RoomCardGone
)

// Database is what the store needs of db.DB, or of a store that embeds it.
type Database interface {
	Transaction(context.Context, func(*db.Tx) error) error
	ReadTransaction(context.Context, func(*db.Tx) error) error
	Query(ctx context.Context, query string, args ...any) (db.Rows, error)
	QueryRow(ctx context.Context, query string, args ...any) db.Row
	Exec(ctx context.Context, query string, args ...any) (db.Result, error)
}

// Store is the shared chats' view of a manager's database. Every change of several rows is one transaction, and a
// line's number is given by the statement that writes it.
type Store struct{ db Database }

// Of is the rooms' store over v; false when v is no database.
func Of(v any) (Store, bool) {
	d, ok := v.(Database)
	return Store{d}, ok
}

// Side is this side's id: propose is kept the first time, and the kept one is answered.
func (s Store) Side(ctx context.Context, propose string) (string, error) {
	raw, err := json.Marshal(propose)
	if err != nil {
		return "", err
	}
	var side string
	err = s.db.Transaction(ctx, func(tx *db.Tx) error {
		if _, err := tx.Exec(ctx, `INSERT INTO settings (key, value, updated_at) VALUES ($1, $2, persona_now())
			ON CONFLICT (key) DO NOTHING`, sideKey, string(raw)); err != nil {
			return err
		}
		return tx.QueryRow(ctx, `SELECT json_extract(value, '$') FROM settings WHERE key = $1`, sideKey).Scan(&side)
	})
	return side, err
}

// ---- rooms and people ----

const roomColumns = `id, name, host, session_id, rev, pending_call, heard_seq, seen_seq, muted, permission_mode, created_at, closed_at, closed_by, removed_at`

// Rooms is every room with its people, the oldest first.
func (s Store) Rooms(ctx context.Context) ([]Room, error) { return s.rooms(ctx, "") }

// Room is room id with its people.
func (s Store) Room(ctx context.Context, id string) (Room, bool, error) {
	rooms, err := s.rooms(ctx, ` WHERE id = $1`, id)
	if err != nil || len(rooms) == 0 {
		return Room{}, false, err
	}
	return rooms[0], true, nil
}

func (s Store) rooms(ctx context.Context, where string, args ...any) ([]Room, error) {
	var out []Room
	err := s.db.ReadTransaction(ctx, func(tx *db.Tx) error {
		rows, err := tx.Query(ctx, `SELECT `+roomColumns+` FROM rooms`+where+` ORDER BY created_at, id`, args...)
		if err != nil {
			return err
		}
		if out, err = db.CollectRows(rows, scanRoom); err != nil {
			return err
		}
		at := make(map[string]int, len(out))
		for i, r := range out {
			at[r.ID] = i
		}
		people, err := tx.Query(ctx, `SELECT room_id, side_id, profile, agreed_at, link_sealed, left_at, groups, reaction_have FROM room_people
			WHERE room_id IN (SELECT id FROM rooms`+where+`) ORDER BY room_id, rowid`, args...)
		if err != nil {
			return err
		}
		defer people.Close()
		for people.Next() {
			var room string
			var p Person
			if err := people.Scan(&room, &p.Side, &p.Profile, &p.Agreed, &p.Link, &p.Left, &p.Groups, &p.ReactionHave); err != nil {
				return err
			}
			if i, ok := at[room]; ok {
				out[i].People = append(out[i].People, p)
			}
		}
		return people.Err()
	})
	return out, err
}

func scanRoom(row db.CollectableRow) (Room, error) {
	var r Room
	err := row.Scan(&r.ID, &r.Name, &r.Host, &r.Session, &r.Rev, &r.Pending, &r.Heard, &r.Seen, &r.Muted, &r.PermissionMode, &r.Created, &r.Closed, &r.ClosedBy, &r.Removed)
	return r, err
}

// Create adds r and its people; false when the id is taken.
func (s Store) Create(ctx context.Context, r Room) (bool, error) {
	created := false
	err := s.db.Transaction(ctx, func(tx *db.Tx) error {
		res, err := tx.Exec(ctx, `INSERT INTO rooms (id, name, host, created_at) VALUES ($1, $2, $3, $4) ON CONFLICT (id) DO NOTHING`,
			r.ID, r.Name, r.Host, r.Created)
		if err != nil || res.RowsAffected() == 0 {
			return err
		}
		for _, p := range r.People {
			if _, err := tx.Exec(ctx, `INSERT INTO room_people (room_id, side_id, profile, agreed_at, link_sealed, left_at, groups)
				VALUES ($1, $2, $3, $4, $5, $6, $7)`, r.ID, p.Side, p.Profile, p.Agreed, p.Link, p.Left, p.Groups); err != nil {
				return err
			}
		}
		created = true
		return nil
	})
	return created, err
}

// Join adds p to an open room that has no other side than its host yet; false when it has one, is closed or is gone.
func (s Store) Join(ctx context.Context, room string, p Person) (bool, error) {
	return s.change(ctx, room, `INSERT INTO room_people (room_id, side_id, profile, link_sealed, groups)
		SELECT $1, $2, $3, $4, $5 FROM rooms r WHERE r.id = $1 AND r.closed_at IS NULL
		AND NOT EXISTS (SELECT 1 FROM room_people p WHERE p.room_id = r.id AND p.side_id <> r.host)`,
		room, p.Side, p.Profile, p.Link, p.Groups)
}

// SetProfile keeps what a side shows of itself; false when it shows that already, or something newer: a profile says
// when it changed (at), and one that says nothing is older than any that does.
func (s Store) SetProfile(ctx context.Context, room, side string, profile json.RawMessage) (bool, error) {
	return s.change(ctx, room, `UPDATE room_people SET profile = $3 WHERE room_id = $1 AND side_id = $2 AND profile <> $3
		AND coalesce(json_extract($3, '$.at'), 0) >= coalesce(json_extract(profile, '$.at'), 0)`,
		room, side, profile)
}

// Agree notes that side's owner said the words are the same; false when that was noted before.
func (s Store) Agree(ctx context.Context, room, side string, at time.Time) (bool, error) {
	return s.change(ctx, room, `UPDATE room_people SET agreed_at = $3 WHERE room_id = $1 AND side_id = $2 AND agreed_at IS NULL`,
		room, side, at)
}

// SetGroups notes whether the side of a link takes part in groups; false when it was noted so.
func (s Store) SetGroups(ctx context.Context, room, side string, groups bool) (bool, error) {
	return s.change(ctx, room, `UPDATE room_people SET groups = $3 WHERE room_id = $1 AND side_id = $2 AND groups <> $3`,
		room, side, groups)
}

// Meet keeps a side of a group as its host told of it: a new row, or a new profile and that it left. An empty profile
// ({}) or an older one changes none, and who left stays left. false: nothing is new.
func (s Store) Meet(ctx context.Context, room string, p Person) (bool, error) {
	return s.change(ctx, room, `INSERT INTO room_people (room_id, side_id, profile, agreed_at, left_at) VALUES ($1, $2, $3, $4, $5)
		ON CONFLICT (room_id, side_id) DO UPDATE SET
			profile = CASE WHEN excluded.profile = '{}'
				OR coalesce(json_extract(excluded.profile, '$.at'), 0) < coalesce(json_extract(room_people.profile, '$.at'), 0)
				THEN room_people.profile ELSE excluded.profile END,
			left_at = coalesce(room_people.left_at, excluded.left_at)
		WHERE excluded.profile <> '{}' AND room_people.profile <> excluded.profile
				AND coalesce(json_extract(excluded.profile, '$.at'), 0) >= coalesce(json_extract(room_people.profile, '$.at'), 0)
			OR room_people.left_at IS NULL AND excluded.left_at IS NOT NULL`,
		room, p.Side, p.Profile, p.Agreed, p.Left)
}

// Close ends a room that was not ended yet, naming the side that did.
func (s Store) Close(ctx context.Context, room, by string, at time.Time) (bool, error) {
	return s.change(ctx, room, `UPDATE rooms SET closed_at = $2, closed_by = $3 WHERE id = $1 AND closed_at IS NULL`,
		room, at, by)
}

// Remove marks a closed room as removed and drops its lines; the room itself stays until it is deleted.
func (s Store) Remove(ctx context.Context, room string, at time.Time) error {
	return s.db.Transaction(ctx, func(tx *db.Tx) error {
		res, err := tx.Exec(ctx, `UPDATE rooms SET removed_at = $2 WHERE id = $1 AND closed_at IS NOT NULL AND removed_at IS NULL`,
			room, at)
		if err != nil || res.RowsAffected() == 0 {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM room_lines WHERE room_id = $1`, room); err != nil {
			return err
		}
		return grow(ctx, tx, room)
	})
}

// change runs one statement on room in a transaction and, when it changed a row, grows the room's rev.
func (s Store) change(ctx context.Context, room, query string, args ...any) (bool, error) {
	changed := false
	err := s.db.Transaction(ctx, func(tx *db.Tx) error {
		res, err := tx.Exec(ctx, query, args...)
		if err != nil || res.RowsAffected() == 0 {
			return err
		}
		changed = true
		return grow(ctx, tx, room)
	})
	return changed, err
}

func grow(ctx context.Context, tx *db.Tx, room string) error {
	_, err := tx.Exec(ctx, `UPDATE rooms SET rev = rev + 1 WHERE id = $1`, room)
	return err
}

// Delete removes a room with its people and lines.
func (s Store) Delete(ctx context.Context, room string) error {
	_, err := s.db.Exec(ctx, `DELETE FROM rooms WHERE id = $1`, room)
	return err
}

// SetLink keeps the sealed link to a side; "" forgets it.
func (s Store) SetLink(ctx context.Context, room, side, sealed string) error {
	_, err := s.db.Exec(ctx, `UPDATE room_people SET link_sealed = $3 WHERE room_id = $1 AND side_id = $2`, room, side, sealed)
	return err
}

// SetSession keeps the conversation of our assistant for a room.
func (s Store) SetSession(ctx context.Context, room, session string) error {
	_, err := s.db.Exec(ctx, `UPDATE rooms SET session_id = $2 WHERE id = $1`, room, session)
	return err
}

// SetHeard moves the last line our assistant has read forward.
func (s Store) SetHeard(ctx context.Context, room string, seq int64) error {
	_, err := s.db.Exec(ctx, `UPDATE rooms SET heard_seq = $2 WHERE id = $1 AND heard_seq < $2`, room, seq)
	return err
}

// SetSeen moves the last line the owner has read forward; false when it was there.
func (s Store) SetSeen(ctx context.Context, room string, seq int64) (bool, error) {
	res, err := s.db.Exec(ctx, `UPDATE rooms SET seen_seq = $2 WHERE id = $1 AND seen_seq < $2`, room, seq)
	return err == nil && res.RowsAffected() > 0, err
}

// SetPermissionMode changes only this installation's assistant. It never advances the shared revision.
func (s Store) SetPermissionMode(ctx context.Context, room, mode string) error {
	_, err := s.db.Exec(ctx, `UPDATE rooms SET permission_mode = $2 WHERE id = $1`, room, mode)
	return err
}

// SetMuted turns a room's notices off or on; false when they were so.
func (s Store) SetMuted(ctx context.Context, room string, muted bool) (bool, error) {
	res, err := s.db.Exec(ctx, `UPDATE rooms SET muted = $2 WHERE id = $1 AND muted <> $2`, room, muted)
	return err == nil && res.RowsAffected() > 0, err
}

// ---- lines ----

const lineColumns = `id, room_id, coalesce(seq, 0), kind, side_id, by_assistant, body, held, todo_id, at, collected, call_names, task_call, reply_to, exchange_stopped, proposal_origin, legacy_call`

// next is the number after the last one of room $2.
const next = `(SELECT coalesce(max(seq), 0) + 1 FROM room_lines WHERE room_id = $2)`

func scanLine(row db.CollectableRow) (Line, error) {
	var l Line
	err := row.Scan(&l.ID, &l.Room, &l.Seq, &l.Kind, &l.Side, &l.Assistant, &l.Body, &l.Held, &l.Todo, &l.At, &l.Collected, &l.Names, &l.Call, &l.ReplyTo, &l.Stopped, &l.Origin, &l.Limited)
	return l, err
}

func (s Store) lines(ctx context.Context, query string, args ...any) ([]Line, error) {
	rows, err := s.db.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	return db.CollectRows(rows, scanLine)
}

func lineByID(ctx context.Context, tx *db.Tx, id string) (Line, bool, error) {
	l, err := scanLine(tx.QueryRow(ctx, `SELECT `+lineColumns+` FROM room_lines WHERE id = $1`, id))
	if errors.Is(err, db.ErrNoRows) {
		return Line{}, false, nil
	}
	return l, err == nil, err
}

// Line is the line id.
func (s Store) Line(ctx context.Context, id string) (Line, bool, error) {
	l, err := scanLine(s.db.QueryRow(ctx, `SELECT `+lineColumns+` FROM room_lines WHERE id = $1`, id))
	if errors.Is(err, db.ErrNoRows) {
		return Line{}, false, nil
	}
	return l, err == nil, err
}

// Attachment reads one file in its room. No bytes are read for history, counts or notifications.
func (s Store) Attachment(ctx context.Context, room, line string, index int) ([]byte, error) {
	var data []byte
	err := s.db.QueryRow(ctx, `SELECT f.data FROM room_line_attachments f JOIN room_lines l ON l.id=f.line_id
 WHERE l.room_id=$1 AND f.line_id=$2 AND f.position=$3 AND l.held<>$4`, room, line, index, HeldTaken).Scan(&data)
	if errors.Is(err, db.ErrNoRows) {
		return nil, nil
	}
	return data, err
}

// Pin the local address book at acceptance. No address or identity supplied
// by another installation can decide who runs on this one.
func recordNames(ctx context.Context, tx *db.Tx, l Line) error {
	if l.Kind != assistantwire.RoomKindSaid && l.Kind != assistantwire.RoomKindRoomTask || l.Held != "" {
		return nil
	}
	var body struct {
		Text string `json:"text"`
	}
	if err := json.Unmarshal(l.Body, &body); err != nil {
		return err
	}
	mentions := strings.ContainsAny(body.Text, "@＠")
	if !mentions && (l.Assistant || l.ReplyTo == "") {
		return nil
	}
	// The quote was validated on insert. Pin its assistant author with the
	// active names so replay never depends on the current history window.
	_, err := tx.Exec(ctx, `UPDATE room_lines SET call_names=(
  SELECT json_group_array(json_object('side',p.side_id,'name',json_extract(p.profile,'$.name'),
   'assistant',json_extract(p.profile,'$.assistant'),'calls',json(p.profile -> '$.calls'),
   'quoted',json(CASE WHEN q.id IS NOT NULL THEN 'true' END)))
  FROM room_people p LEFT JOIN room_lines q ON q.id=$3 AND q.side_id=p.side_id AND q.by_assistant=1
  WHERE p.room_id=$2 AND p.left_at IS NULL AND ($4 OR q.id IS NOT NULL)
 ) WHERE id=$1`, l.ID, l.Room, l.ReplyTo, mentions)
	return err
}

// insert numbers a host's line, takes the host's number on a follower and leaves a pending line unnumbered.
// Resolve quotes in this transaction so earlier lines in the same frame are already visible.
func insert(ctx context.Context, tx *db.Tx, l Line, number bool) (bool, error) {
	if l.Chain != "" {
		var stopped bool
		if err := tx.QueryRow(ctx, `SELECT exchange_stopped FROM room_lines WHERE room_id=$1 AND id=$2`, l.Room, l.Chain).Scan(&stopped); err != nil {
			return false, err
		}
		if stopped {
			return false, ErrExchangeStopped
		}
	}
	if l.Kind == assistantwire.RoomKindRoomTask || l.Kind == assistantwire.RoomKindSaid || l.Kind == assistantwire.RoomKindEvent {
		var closed bool
		if err := tx.QueryRow(ctx, `SELECT closed_at IS NOT NULL FROM rooms WHERE id=$1`, l.Room).Scan(&closed); err != nil {
			return false, err
		}
		if closed {
			return false, ErrRoomClosed
		}
	}
	if l.ReplyTo != "" {
		var visible bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM room_lines
			WHERE id=$1 AND room_id=$2 AND seq IS NOT NULL AND held='' AND kind IN ('said','ask')
			AND ($3=0 OR seq<$3))`, l.ReplyTo, l.Room, l.Seq).Scan(&visible); err != nil {
			return false, err
		}
		if !visible {
			l.ReplyTo = ""
		}
	}
	res, err := tx.Exec(ctx, `INSERT INTO room_lines (id, room_id, seq, kind, side_id, by_assistant, body, held, todo_id, at, task_call, reply_to, proposal_origin)
		VALUES ($1, $2, CASE WHEN $3 THEN `+next+` ELSE nullif($4,0) END, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
		ON CONFLICT DO NOTHING`,
		l.ID, l.Room, number, l.Seq, l.Kind, l.Side, l.Assistant, l.Body, l.Held, l.Todo, l.At, l.Call, l.ReplyTo, l.Origin)
	if err != nil || res.RowsAffected() == 0 {
		return false, err
	}
	for i, file := range l.Files {
		if _, err := tx.Exec(ctx, `INSERT INTO room_line_attachments (line_id,position,data) VALUES ($1,$2,$3)`, l.ID, i, file.Data); err != nil {
			return false, err
		}
	}
	return true, recordNames(ctx, tx, l)
}

// ErrOpenQuestion reports a second question before the previous one was settled.
var ErrOpenQuestion = errors.New("room_confirm: this assistant already has an open question")

func checkQuestion(ctx context.Context, tx *db.Tx, l Line) error {
	if l.Kind == assistantwire.RoomKindAsk {
		var pending bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM room_lines q
 WHERE q.room_id=$1 AND q.side_id=$2 AND q.kind='ask' AND q.held='' AND q.id<>$3
 AND NOT EXISTS (SELECT 1 FROM room_lines e WHERE e.room_id=q.room_id AND e.kind='event'
 AND json_extract(e.body,'$.what')='closed' AND json_extract(e.body,'$.ask')=q.id))`, l.Room, l.Side, l.ID).Scan(&pending); err != nil {
			return err
		}
		if pending {
			return ErrOpenQuestion
		}
	}
	return nil
}

// Write adds a line of this side once, by its id, and numbers it when number (the host's, unless it is held). It
// answers the line as kept and whether it was new.
func (s Store) Write(ctx context.Context, l Line, number bool) (Line, bool, error) {
	var out Line
	added := false
	err := s.db.Transaction(ctx, func(tx *db.Tx) error {
		var err error
		if err := checkQuestion(ctx, tx, l); err != nil {
			return err
		}
		l.Seq = 0
		if added, err = insert(ctx, tx, l, number && l.Held == ""); err != nil {
			return err
		}
		if added {
			if err := grow(ctx, tx, l.Room); err != nil {
				return err
			}
		}
		out, _, err = lineByID(ctx, tx, l.ID)
		if err == nil && added && l.CollectReplyTo {
			return collect(ctx, tx, l.Room, out.ReplyTo)
		}
		return err
	})
	return out, added, err
}

// Receive keeps the lines a member sent (the host), numbered in their order, and answers those it did not have. A line
// it has keeps its first words.
func (s Store) Receive(ctx context.Context, room string, lines []Line) ([]Line, error) {
	var added []Line
	err := s.db.Transaction(ctx, func(tx *db.Tx) error {
		added = nil
		for _, l := range lines {
			l.Room, l.Held, l.Todo, l.Call, l.Origin = room, "", "", "", ""
			l.Seq = 0
			ok, err := insert(ctx, tx, l, true)
			if err != nil {
				return err
			}
			if !ok {
				continue
			}
			kept, _, err := lineByID(ctx, tx, l.ID)
			if err != nil {
				return err
			}
			added = append(added, kept)
		}
		if len(added) == 0 {
			return nil
		}
		return grow(ctx, tx, room)
	})
	return added, err
}

// Follow keeps the numbered lines the host sent (a member). Of side's own lines it takes only the number, also of one
// taken back after it left; one it does not know is dropped. Of the others' it takes the whole line, once: a line it has
// keeps its first words. It answers the others' lines it did not have.
func (s Store) Follow(ctx context.Context, room, side string, lines []Line) ([]Line, error) {
	var added []Line
	err := s.db.Transaction(ctx, func(tx *db.Tx) error {
		added = nil
		changed := false
		for _, l := range lines {
			if l.Seq <= 0 {
				continue
			}
			l.Room, l.Held, l.Todo, l.Call, l.Origin = room, "", "", "", ""
			if l.Side == side {
				res, err := tx.Exec(ctx, `UPDATE room_lines SET seq = $1, held = '' WHERE id = $2 AND room_id = $3 AND side_id = $4
					AND seq IS NULL AND held IN ('', $5)
                    AND EXISTS(SELECT 1 FROM rooms WHERE id=$3 AND closed_at IS NULL)
                    AND NOT EXISTS (SELECT 1 FROM room_lines WHERE room_id = $3 AND seq = $1)`,
					l.Seq, l.ID, room, side, HeldTaken)
				if err != nil {
					return err
				}
				changed = changed || res.RowsAffected() > 0
				continue
			}
			ok, err := insert(ctx, tx, l, false)
			if err != nil {
				return err
			}
			if ok {
				l, _, err = lineByID(ctx, tx, l.ID)
				if err != nil {
					return err
				}
				added = append(added, l)
				changed = true
			}
		}
		if !changed {
			return nil
		}
		return grow(ctx, tx, room)
	})
	return added, err
}

// Release lets an owner's line leave once from one of the allowed states.
func (s Store) Release(ctx context.Context, id string, number bool, from ...string) (Line, bool, error) {
	var out Line
	released := false
	err := s.db.Transaction(ctx, func(tx *db.Tx) error {
		l, found, err := lineByID(ctx, tx, id)
		out = l
		if err != nil || !found || l.Held == "" || !slices.Contains(from, l.Held) {
			return err
		}
		set := `held = ''`
		if number {
			set += `, seq = ` + next
		}
		if res, err := tx.Exec(ctx, `UPDATE room_lines SET `+set+` WHERE id=$1 AND room_id=$2
            AND EXISTS(SELECT 1 FROM rooms WHERE id=$2 AND closed_at IS NULL)`, id, l.Room); err != nil || res.RowsAffected() == 0 {
			return err
		}
		l.Held = ""
		if err := recordNames(ctx, tx, l); err != nil {
			return err
		}
		released = true
		if err := grow(ctx, tx, l.Room); err != nil {
			return err
		}
		out, _, err = lineByID(ctx, tx, id)
		return err
	})
	return out, released, err
}

// Hold keeps back a line that is in its five seconds for held.
func (s Store) Hold(ctx context.Context, id, held string) (bool, error) {
	changed := false
	err := s.db.Transaction(ctx, func(tx *db.Tx) error {
		var room string
		err := tx.QueryRow(ctx, `UPDATE room_lines SET held = $2 WHERE id = $1 AND held = 'five_seconds' RETURNING room_id`,
			id, held).Scan(&room)
		if errors.Is(err, db.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		changed = true
		return grow(ctx, tx, room)
	})
	return changed, err
}

// TakeBack removes a line that has no number. With keepReleased, a line that was let go and may have arrived stays as
// a mark (HeldTaken) in its place. false: there is no such line to take back.
func (s Store) TakeBack(ctx context.Context, id string, keepReleased bool) (bool, error) {
	changed := false
	err := s.db.Transaction(ctx, func(tx *db.Tx) error {
		l, found, err := lineByID(ctx, tx, id)
		if err != nil || !found || l.Seq != 0 || l.Held == HeldTaken {
			return err
		}
		query := `DELETE FROM room_lines WHERE id = $1`
		if keepReleased && l.Held == "" {
			query = `UPDATE room_lines SET held = '` + HeldTaken + `' WHERE id = $1`
		}
		if _, err := tx.Exec(ctx, query, id); err != nil {
			return err
		}
		changed = true
		return grow(ctx, tx, l.Room)
	})
	return changed, err
}

// Last is the number of the room's last numbered line, 0 for none.
func (s Store) Last(ctx context.Context, room string) (int64, error) {
	var seq int64
	err := s.db.QueryRow(ctx, `SELECT coalesce(max(seq), 0) FROM room_lines WHERE room_id = $1`, room).Scan(&seq)
	return seq, err
}

// PeerMessages holds the newest peer message per address. Unaddressed
// messages are keyed by the empty string. No message text leaves the store.
type PeerMessages map[string]int64

func (m PeerMessages) After(seq int64, line string) bool {
	if line != "" {
		return max(m[line], m[""]) > seq
	}
	for _, last := range m {
		if last > seq {
			return true
		}
	}
	return false
}

// PeerMessagesAfter reads one window for all private waits in this room.
func (s Store) PeerMessagesAfter(ctx context.Context, room, side string, seq int64) (PeerMessages, error) {
	rows, err := s.db.Query(ctx, `SELECT coalesce(
		CASE kind WHEN 'said' THEN nullif(json_extract(body,'$.answers'),'')
		          WHEN 'answer' THEN json_extract(body,'$.ask') END,reply_to) AS address,max(seq)
		FROM room_lines WHERE room_id=$1 AND seq>$2 AND side_id<>$3 AND kind IN ('said','ask','answer')
		GROUP BY address`, room, seq, side)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	m := PeerMessages{}
	for rows.Next() {
		var line string
		var last int64
		if err := rows.Scan(&line, &last); err != nil {
			return nil, err
		}
		m[line] = last
	}
	return m, rows.Err()
}

// Covered extends a verified prefix. A sparse page can contain later chat
// lines before an earlier task is readable by this installation.
func (s Store) Covered(ctx context.Context, room string, after int64) (int64, error) {
	rows, err := s.db.Query(ctx, `SELECT seq FROM room_lines WHERE room_id=$1 AND seq>$2 ORDER BY seq`, room, after)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var seq int64
		if err := rows.Scan(&seq); err != nil {
			return 0, err
		}
		if seq != after+1 {
			break
		}
		after = seq
	}
	return after, rows.Err()
}

// Outgoing filters before pagination so a page of held moves cannot starve
// ordinary messages. Only the host reads numbered lines (empty member).
func (s Store) Outgoing(ctx context.Context, room, member string, after int64, tasks bool, anchors []string) ([]Line, error) {
	const limit = assistantwire.RoomCallLines
	if tasks {
		if member == "" {
			return s.After(ctx, room, after, limit)
		}
		return s.Unsent(ctx, room, member, limit, anchors...)
	}
	const legacy = `SELECT ` + lineColumns + ` FROM room_lines WHERE room_id=$1 AND kind<>'room_task'
   AND (kind<>'said' OR (json_extract(body,'$.outcome') IS NULL AND json_extract(body,'$.room_task_id') IS NULL))`
	if member == "" {
		return s.lines(ctx, legacy+` AND seq>$2 ORDER BY seq LIMIT $3`, room, after, limit)
	}
	return s.lines(ctx, legacy+` AND seq IS NULL AND side_id=$2 AND held='' ORDER BY rowid LIMIT $3`, room, member, limit)
}

// After is up to limit numbered lines after seq, the oldest first.
func (s Store) After(ctx context.Context, room string, seq int64, limit int) ([]Line, error) {
	return s.lines(ctx, `SELECT `+lineColumns+` FROM room_lines WHERE room_id = $1 AND seq > $2 ORDER BY seq LIMIT $3`,
		room, seq, limit)
}

// PageAfter is up to limit numbered lines after seq that a page shows, the oldest first: no answers.
func (s Store) PageAfter(ctx context.Context, room string, seq int64, limit int) ([]Line, error) {
	return s.lines(ctx, `SELECT `+lineColumns+` FROM room_lines WHERE room_id = $1 AND seq > $2 AND kind NOT IN ('answer','room_task')
		ORDER BY seq LIMIT $3`, room, seq, limit)
}

// Unsent is side's lines that have no number and are not held, in the order they were written.
func (s Store) Unsent(ctx context.Context, room, side string, limit int, anchors ...string) ([]Line, error) {
	ids, _ := json.Marshal(anchors)
	return s.lines(ctx, `SELECT `+lineColumns+` FROM room_lines WHERE room_id = $1 AND seq IS NULL AND side_id = $2
		AND held = '' AND (kind <> 'room_task' OR json_extract(body,'$.op') <> 'step'
          OR json_extract(body,'$.room_task_id') IN (SELECT value FROM json_each($4)))
        ORDER BY rowid LIMIT $3`, room, side, limit, string(ids))
}

// Page is up to limit numbered lines before a number (0: the newest ones) and, when before is 0, the lines without a
// number, at most limit of those; all the oldest first. more says there are older ones. Answers are no lines of a page:
// their question has them.
func (s Store) Page(ctx context.Context, room string, before int64, limit int, anchors ...string) ([]Line, bool, error) {
	ids, _ := json.Marshal(anchors)
	lines, err := s.lines(ctx, `SELECT `+lineColumns+` FROM room_lines WHERE room_id = $1 AND seq IS NOT NULL
		AND ($2 = 0 OR seq < $2) AND kind <> 'answer'
        AND (kind <> 'room_task' OR id IN (SELECT value FROM json_each($4)))
        ORDER BY seq DESC LIMIT $3`, room, before, limit+1, string(ids))
	if err != nil {
		return nil, false, err
	}
	more := len(lines) > limit
	lines = lines[:min(len(lines), limit)]
	slices.Reverse(lines)
	if before != 0 {
		return lines, more, nil
	}
	here, err := s.lines(ctx, `SELECT `+lineColumns+` FROM room_lines WHERE room_id = $1 AND seq IS NULL AND held <> $2
		AND (by_assistant=0 OR held='') AND kind NOT IN ('answer','room_task') ORDER BY rowid DESC LIMIT $3`, room, HeldTaken, limit)
	if err != nil {
		return nil, false, err
	}
	slices.Reverse(here)
	return append(lines, here...), more, nil
}

// Talk reads the dialogue from the last personal line before any undelivered
// input or pending return. Only ordinary history, never a trigger, is bounded.
func (s Store) Talk(ctx context.Context, room string, n int) ([]Line, error) {
	query := `SELECT ` + lineColumns + ` FROM room_lines WHERE room_id=$1 AND (kind IN ('said','ask','event','continue') OR task_call<>''
        OR kind='room_task' AND seq IS NOT NULL AND (json_extract(body,'$.answers') IS NOT NULL
          OR json_extract(body,'$.to.kind')='assistant')) AND held='' `
	if n > 0 {
		lines, err := s.lines(ctx, query+`ORDER BY seq IS NULL DESC,seq DESC,rowid DESC LIMIT $2`, room, n)
		slices.Reverse(lines)
		return lines, err
	}
	return s.lines(ctx, query+`AND (seq IS NULL OR kind='room_task'
    OR kind='said' AND (call_names<>'[]' OR json_extract(body,'$.answers') IS NOT NULL)
    OR seq >= coalesce((
    SELECT max(seq) FROM room_lines WHERE room_id=$1 AND kind='said' AND by_assistant=0
    AND seq <= (SELECT min(cursor) FROM (
      SELECT heard_seq AS cursor FROM rooms WHERE id=$1
      UNION ALL SELECT min(seq) FROM room_lines WHERE room_id=$1 AND by_assistant=1 AND collected=0
        AND call_names<>'[]' AND side_id=(SELECT json_extract(value,'$') FROM settings WHERE key=$2)
    ))
  ),0)) ORDER BY seq IS NULL,seq,rowid`, room, sideKey)
}

func collect(ctx context.Context, tx *db.Tx, room, id string) error {
	if id == "" {
		return nil
	}
	_, err := tx.Exec(ctx, `UPDATE room_lines SET collected=1 WHERE room_id=$1 AND id=$2`, room, id)
	return err
}

// Admit stores the conversation, input cursor, call receipt and pending
// response together so a crash cannot acknowledge an untracked request.
func (s Store) Admit(ctx context.Context, room, session string, heard int64, collected, pending string) error {
	return s.db.Transaction(ctx, func(tx *db.Tx) error {
		if err := collect(ctx, tx, room, collected); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE rooms SET heard_seq=max(heard_seq,$2),session_id=$3,pending_call=$4 WHERE id=$1`, room, heard, session, pending)
		return err
	})
}

// Published finishes only the matching delivery.
func (s Store) Published(ctx context.Context, room, id string) error {
	_, err := s.db.Exec(ctx, `UPDATE rooms SET pending_call='' WHERE id=$1 AND pending_call=$2`, room, id)
	return err
}

// Questions are what says how a room's questions stand: its ask and answer lines and the host's closed and left events
// that are in the room for good, the numbered ones first in their order, then ours that have no number yet.
func (s Store) Questions(ctx context.Context, room string) ([]Line, error) {
	return s.lines(ctx, `SELECT `+lineColumns+` FROM (
		SELECT rowid AS n, * FROM room_lines WHERE room_id = $1 AND kind IN ('ask', 'answer') AND held = ''
		UNION ALL SELECT rowid AS n, * FROM room_lines WHERE room_id = $1 AND kind = 'event' AND held = ''
			AND json_extract(body, '$.what') IN ('closed', 'left')
		) ORDER BY seq IS NULL, seq, n`, room)
}

// Tasks are the task lines that are in the room for good, in their order: each card's first and newest are among them.
func (s Store) Tasks(ctx context.Context, room string) ([]Line, error) {
	return s.lines(ctx, `SELECT `+lineColumns+` FROM room_lines WHERE room_id = $1 AND kind = 'task' AND held = ''
		ORDER BY seq IS NULL, seq, rowid`, room)
}

// Waiting are the lines of every room that are in their five seconds.
func (s Store) Waiting(ctx context.Context) ([]Line, error) {
	return s.lines(ctx, `SELECT `+lineColumns+` FROM room_lines WHERE seq IS NULL AND held = 'five_seconds' ORDER BY rowid`)
}

// Cards is the newest line of each task card that is in the room for good, the oldest card first.
func (s Store) Cards(ctx context.Context, room string) ([]Line, error) {
	return s.lines(ctx, `SELECT `+lineColumns+` FROM room_lines WHERE rowid IN (SELECT newest FROM (
		SELECT rowid AS newest, row_number() OVER (PARTITION BY side_id, json_extract(body, '$.card')
		ORDER BY seq IS NULL DESC, seq DESC, rowid DESC) AS n FROM room_lines WHERE room_id = $1 AND kind = 'task' AND held = ''
		) WHERE n = 1) ORDER BY seq IS NULL, seq, rowid`, room)
}

// WriteCard writes l, a task line of our to-do l.Todo, when it says something the to-do's card does not: l.Body carries
// the id a new card gets, a card there is keeps its own. A title that differs on a card that is gone is nothing new, and
// a to-do without a card gets none that is gone. It answers the line written and whether it wrote one.
func (s Store) WriteCard(ctx context.Context, l Line, number, ready bool, check StepCheck) (Line, bool, error) {
	var out Line
	written := false
	err := s.db.Transaction(ctx, func(tx *db.Tx) error {
		var next assistantwire.RoomTaskBody
		if err := json.Unmarshal(l.Body, &next); err != nil {
			return err
		}
		var task, room string
		var step assistantwire.RoomTaskStep
		err := tx.QueryRow(ctx, `SELECT room_id,room_task_id,step_id,version FROM room_task_steps WHERE todo_id=$1`, l.Todo).Scan(&room, &task, &step.StepID, &step.Version)
		if err == nil {
			if room != l.Room {
				return ErrBinding
			}
			out, written, err = writeStep(ctx, tx, l, number && ready, task, step, next, check)
			return err
		}
		if !errors.Is(err, db.ErrNoRows) {
			return err
		}
		var kind, card, title, state string
		err = tx.QueryRow(ctx, `SELECT kind,coalesce(json_extract(body, '$.card'),''), coalesce(json_extract(body, '$.title'),''), coalesce(json_extract(body, '$.state'),'')
			FROM room_lines WHERE kind IN ('task','room_task') AND todo_id = $1 AND todo_id <> '' AND room_id = $2
			ORDER BY seq IS NULL DESC, seq DESC, rowid DESC LIMIT 1`, l.Todo, l.Room).Scan(&kind, &card, &title, &state)
		had := err == nil
		if err != nil && !errors.Is(err, db.ErrNoRows) {
			return err
		}
		// Withdrawal ended the binding. A late worker snapshot cannot
		// reappear as a standalone public card.
		if kind == assistantwire.RoomKindRoomTask {
			return nil
		}
		if had {
			if next.State == state && (next.Title == title || state == cardGone) {
				return nil
			}
			next.Card = card
		} else if next.State == cardGone {
			return nil
		}
		if l.Body, err = json.Marshal(next); err != nil {
			return err
		}
		if written, err = insert(ctx, tx, l, number); err != nil || !written {
			return err
		}
		if err := grow(ctx, tx, l.Room); err != nil {
			return err
		}
		out, _, err = lineByID(ctx, tx, l.ID)
		return err
	})
	return out, written, err
}

// Unread is how many said and ask lines after seen side's owner did not write, and when the room's newest line was
// written (zero: it has none).
func (s Store) Unread(ctx context.Context, room, side string, seen int64) (int, time.Time, error) {
	var unread int
	var last *time.Time
	err := s.db.QueryRow(ctx, `SELECT count(*) FILTER (WHERE kind IN ('said', 'ask') AND seq > $3 AND NOT (side_id = $2 AND by_assistant = 0)),
		max(at) FILTER (WHERE held <> $4) FROM room_lines WHERE room_id = $1`, room, side, seen, HeldTaken).Scan(&unread, &last)
	if err != nil || last == nil {
		return unread, time.Time{}, err
	}
	return unread, *last, nil
}
