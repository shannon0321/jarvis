package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistant/agentguard"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/sessionlist"
)

const agentArchiveTimeout = 3 * time.Second

type agentArchive struct {
	Session         managerstore.ArchiveSummary `json:"session"`
	Archived        bool                        `json:"archived"`
	ExplicitRestore bool                        `json:"explicit_restore,omitempty"`
	ChangedAt       time.Time                   `json:"changed_at"`
	// ClosedAt: "Archive and close" closed its agent then (agent_archive_close.go). Whatever the agent wrote while it
	// was being closed is not new activity: only activity after this moment restores the session.
	ClosedAt time.Time `json:"closed_at,omitempty"`
	// ForcedWaitStatus fences the verified pre-close inventory generation.
	ForcedWaitStatus string `json:"forced_wait_status,omitempty"`
	// wrote is the archive's write that last changed the record (agentArchiveBook.writes), kept in memory only: 0 for
	// a record as loaded, written before anything this process read.
	wrote uint64
}

// activeAfter is the moment after which source activity restores the archived session. A row archived with no time of
// its own (an Antigravity CLI pane's row has none, #13710) counts activity from the archive on, not from the beginning
// of time: the conversation's own row, listed with its last change once the pane is gone, is not new activity (#14520).
func (rec agentArchive) activeAfter() time.Time {
	at := rec.Session.UpdatedAt
	if at.IsZero() {
		at = rec.ChangedAt
	}
	if rec.ClosedAt.After(at) {
		return rec.ClosedAt
	}
	return at
}

// archiveSessionOf is the id a row's archive record is kept under, its archive key: for an Antigravity CLI pane's row,
// the id its conversation is listed under once no pane shows it, agy-<conversation id>, which the row names first among
// its aliases (AGENTS/protocol/protocol.md "Agent session archives"); else its own (#14520). The archive then follows the
// conversation to whichever row lists it next, and is not kept under a pane's id, which the engine gives to another
// conversation later.
func archiveSessionOf(s proto.Session) string {
	return s.ConversationID()
}

// A just-closed confirmation can remain in a node's cached list until its next push.
// New work or a newer transcript still restores it; the old blocked snapshot cannot undo the close.
//
// mark is the archive's write count when s was read from the node's list (archiveMark). A row read before the
// record last changed says nothing about activity after that: a reader that read the list while the agent still
// worked or waited on the user, then waited for the archive's lock while the agent was closed and archived, would
// otherwise restore it for good (#4372). The next list read weighs it again.
func (rec agentArchive) active(s proto.Session, mark uint64) bool {
	if rec.wrote > mark {
		return false
	}
	waitingSnapshot := s.Status == proto.StatusBlocked ||
		rec.ForcedWaitStatus != "" && s.Status == rec.ForcedWaitStatus && s.UpdatedAt.Equal(rec.Session.UpdatedAt)
	return s.UpdatedAt.After(rec.activeAfter()) || agentArchiveBusy(s) && (rec.ClosedAt.IsZero() || !waitingSnapshot)
}

type agentArchiveBook struct {
	once      sync.Once
	gate      chan struct{}
	snapshots sync.Map // machine ID → immutable archive rows
	// Keep the read fence for writes preceding the first inventory for a machine.
	uncachedWrites map[string]map[string]uint64
	// Pending automatic restores survive subsequent idle snapshots if a database
	// write fails. They are retried; they are never reported as persisted success.
	pending map[string]bool
	// writes counts the record writes (saveAgentArchivesLocked), which stamp each record they change.
	writes atomic.Uint64
	// tails are the machines' archive-only rows as keys (archiveTail), under the gate.
	tails map[string]archiveTail
}

// archiveTail is the keys of a machine's records its node does not list, sorted: the rows its whole list appends
// after the node's (#6836). It stays good while the record set (records, never changed once published) and the
// listed keys that have a record are what it was made for: a list that changes in other rows, as on almost every
// push, reuses it instead of going through every record of the machine and sorting their keys again.
type archiveTail struct {
	records *map[string]agentArchive
	listed  string
	keys    []string
	// restored and archived are keys split by the record's Archived, in keys' order: the rows the apps see, and the
	// ones a hub that takes them apart gets in fleet.archived.
	restored, archived []string
}

// splitTail splits keys by their records' Archived (archiveTail).
func splitTail(records map[string]agentArchive, keys []string) (restored, archived []string) {
	for _, key := range keys {
		if records[key].Archived {
			archived = append(archived, key)
		} else {
			restored = append(restored, key)
		}
	}
	return restored, archived
}

// archiveMark is taken before reading a list the archive is applied to (archivedSessions): the records written
// after it are newer than anything the list shows.
func (svc *Service) archiveMark() uint64 { return svc.agentArchives.writes.Load() }

// Archive mutations serialize through a cancellable gate. Readers of published
// visibility metadata do not wait for a database operation holding the gate.
func (b *agentArchiveBook) lock(ctx context.Context) error {
	b.once.Do(func() { b.gate = make(chan struct{}, 1) })
	select {
	case b.gate <- struct{}{}:
		if err := ctx.Err(); err != nil {
			<-b.gate
			return err
		}
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
func (b *agentArchiveBook) unlock() { <-b.gate }

func (b *agentArchiveBook) snapshot(machine string) *map[string]agentArchive {
	records, _ := b.snapshots.Load(machine)
	out, _ := records.(*map[string]agentArchive)
	return out
}

func (svc *Service) loadAgentArchivesLocked(ctx context.Context, machine string) (*map[string]agentArchive, error) {
	b := &svc.agentArchives
	if records := b.snapshot(machine); records != nil {
		return records, nil
	}
	store := svc.archiveStore()
	if store == nil {
		return nil, errors.New("no database")
	}
	rows, err := store.SessionArchives(ctx, machine)
	if err != nil {
		return nil, err
	}
	records := make(map[string]agentArchive, len(rows))
	for _, row := range rows {
		key := runtimeListID(machine, row.Session.SessionID)
		rec := archiveRecord(row)
		rec.wrote = b.uncachedWrites[machine][key]
		records[key] = rec
	}
	delete(b.uncachedWrites, machine)
	b.snapshots.Store(machine, &records)
	return &records, nil
}

func (svc *Service) readAgentArchive(ctx context.Context, machine, session string) (agentArchive, bool, error) {
	if records := svc.agentArchives.snapshot(machine); records != nil {
		rec, ok := (*records)[runtimeListID(machine, session)]
		return rec, ok, nil
	}
	store := svc.archiveStore()
	if store == nil {
		return agentArchive{}, false, errors.New("no database")
	}
	row, ok, err := store.SessionArchive(ctx, machine, session)
	return archiveRecord(row), ok, err
}

func archiveRecord(row managerstore.SessionArchive) agentArchive {
	return agentArchive{Session: row.Session, Archived: row.Archived, ExplicitRestore: row.ExplicitRestore,
		ChangedAt: row.ChangedAt, ClosedAt: row.ClosedAt, ForcedWaitStatus: row.ForcedWaitStatus}
}

func archiveSummary(s proto.Session) managerstore.ArchiveSummary {
	return managerstore.SummarizeArchive(agentguard.ArchiveSnapshot(s))
}

func (svc *Service) saveAgentArchivesLocked(ctx context.Context, machine string, changed map[string]agentArchive, wish *agentNativeArchive) error {
	store := svc.archiveStore()
	if store == nil {
		return errors.New("no database")
	}
	b := &svc.agentArchives
	n := b.writes.Add(1)
	rows := make([]managerstore.SessionArchive, 0, len(changed))
	for key, rec := range changed {
		rec.wrote = n
		changed[key] = rec
		rows = append(rows, managerstore.SessionArchive{Session: rec.Session, Archived: rec.Archived, ExplicitRestore: rec.ExplicitRestore,
			ChangedAt: rec.ChangedAt, ClosedAt: rec.ClosedAt, ForcedWaitStatus: rec.ForcedWaitStatus})
	}
	var native *managerstore.NativeSessionArchive
	if wish != nil {
		svc.agentNative.saveMu.Lock()
		defer svc.agentNative.saveMu.Unlock()
		row := nativeArchiveRow(*wish)
		native = &row
	}
	if err := store.PutSessionArchives(ctx, rows, native); err != nil {
		return err
	}
	if records := b.snapshot(machine); records != nil {
		next := maps.Clone(*records)
		maps.Copy(next, changed)
		b.snapshots.Store(machine, &next)
	} else {
		if b.uncachedWrites == nil {
			b.uncachedWrites = map[string]map[string]uint64{}
		}
		if b.uncachedWrites[machine] == nil {
			b.uncachedWrites[machine] = map[string]uint64{}
		}
		for key := range changed {
			b.uncachedWrites[machine][key] = n
		}
	}
	if wish != nil {
		svc.enqueueNativeArchiveWish(*wish)
	}
	return nil
}

func agentArchiveBusy(s proto.Session) bool { return agentguard.ArchiveBusy(s) }

// archivedSessions overlays the manager's durable visibility on the current
// inventory and retains old archived/restored rows beyond its seven-day window.
// Observed new activity permanently restores a row, including a busy-to-idle
// transition with no timestamp change. Only that transition writes the database.
// mark is archiveMark taken before list was read: a record changed after it is not
// weighed against the list (agentArchive.active).
func (svc *Service) archivedSessions(ctx context.Context, machine string, list []proto.Session, mark uint64) ([]proto.Session, bool, error) {
	a, changed, err := svc.applyArchives(ctx, machine, list, mark, true)
	return sessionlist.Visible(a.whole(), svc.sessionNotes(ctx, machine).Hidden), changed, err
}

// archivedListed is archivedSessions without the rows only the archive keeps: list's own rows with the archive's
// marks, and its restores, for a reader of rows the node lists (listedSession, listedSessions). The records the
// machine has gathered over months are not copied for it.
func (svc *Service) archivedListed(ctx context.Context, machine string, list []proto.Session, mark uint64) ([]proto.Session, error) {
	a, _, err := svc.applyArchives(ctx, machine, list, mark, false)
	return a.list, err
}

// archiveApplied is the archive applied to a machine's list: the list's own rows with the archive's marks, and, when
// asked for, the keys of the rows only the archive has (tail) with the records they are in. records is never changed
// once published (saveAgentArchivesLocked replaces it), so it is read after the archive's lock is let go.
type archiveApplied struct {
	list    []proto.Session
	records map[string]agentArchive
	tail    []string
	// restored and archived are tail split by the records' Archived (archiveTail).
	restored, archived []string
	// of and listed are what the tail was made for (archiveTail): the record set's identity and the listed keys with
	// a record, in list order.
	of     *map[string]agentArchive
	listed string
}

// whole is the machine's whole list: its own rows, then the archive's rows in tail's order. It grows list once.
func (a archiveApplied) whole() []proto.Session {
	if len(a.tail) == 0 {
		return a.list
	}
	list := slices.Grow(a.list, len(a.tail))
	for _, key := range a.tail {
		list = append(list, archiveRow(a.records[key]))
	}
	return list
}

// applyArchives applies the archive to list (archivedSessions); rest: the keys of the archive's rows list does not
// have are wanted too.
func (svc *Service) applyArchives(ctx context.Context, machine string, list []proto.Session, mark uint64, rest bool) (archiveApplied, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, agentArchiveTimeout)
	defer cancel()
	b := &svc.agentArchives
	// listed stays a variable of its own until the result is made: escape analysis follows a struct as one, and
	// listed leaks (tailKeys keeps parts of it), which would take the caller's list to the heap with it.
	if err := b.lock(ctx); err != nil {
		records := b.snapshot(machine)
		if records == nil {
			return archiveApplied{list: list}, false, err
		}
		list = suppressManagedMirrors(machine, list, *records)
		listed := markAgentArchives(machine, list, *records, nil, mark)
		var t archiveTail
		if rest {
			t.keys = tailKeys(machine, *records, listed)
			t.restored, t.archived = splitTail(*records, t.keys)
		}
		return archiveApplied{list: list, records: *records, of: records, listed: listed, tail: t.keys, restored: t.restored,
			archived: t.archived}, false, err
	}
	defer b.unlock()
	of, err := svc.loadAgentArchivesLocked(ctx, machine)
	if err != nil {
		return archiveApplied{list: list}, false, err
	}
	records := *of
	if len(records) == 0 {
		return archiveApplied{list: agentguard.SuppressManagedMirrors(list, nil), of: of}, false, nil
	}
	list = suppressManagedMirrors(machine, list, records)
	var next map[string]agentArchive
	for _, s := range list {
		rec, ok := rowArchive(machine, s, records, nil)
		if !ok || !rec.Archived {
			continue
		}
		// The restore goes under the row's archive key, newer than the record that archived it (under that key, or
		// under an id the row went by, which stays as it was).
		sid := archiveSessionOf(s)
		key := runtimeListID(machine, sid)
		if rec.active(s, mark) {
			if b.pending == nil {
				b.pending = map[string]bool{}
			}
			b.pending[key] = true
		}
		if b.pending[key] {
			rec.Archived = false
			rec.ChangedAt = nextAgentArchiveChangedAt(rec.ChangedAt)
			rec.Session = archiveSummary(s)
			rec.Session.MachineID, rec.Session.SessionID = machine, sid
			if next == nil {
				next = map[string]agentArchive{}
			}
			next[key] = rec
		}
	}
	var saveErr error
	if next != nil {
		saveErr = svc.saveAgentArchivesLocked(ctx, machine, next, nil)
		if saveErr == nil {
			for key := range next {
				delete(b.pending, key)
			}
			of = b.snapshot(machine)
			records = *of
		}
	}
	listed := markAgentArchives(machine, list, records, b.pending, mark)
	var t archiveTail
	if rest {
		t = b.tailFor(machine, of, records, listed)
	}
	return archiveApplied{list: list, records: records, of: of, listed: listed, tail: t.keys, restored: t.restored,
		archived: t.archived}, next != nil && saveErr == nil, saveErr
}

// archivedInventory is machine's whole list with the archive applied (archivedSessions), its children folded under
// their parents among the rows left listed (foldInventory).
func (svc *Service) archivedInventory(ctx context.Context, machine string) ([]proto.Session, bool, error) {
	return svc.archivedInventoryAtMark(ctx, machine, svc.archiveMark())
}

// archivedInventoryAtMark applies only activity visible at mark, so a publisher cannot undo an archive written after
// the operation whose publication it is finishing.
func (svc *Service) archivedInventoryAtMark(ctx context.Context, machine string, mark uint64) ([]proto.Session, bool, error) {
	list, changed, err := svc.archivedSessions(ctx, machine, svc.decoratedUnarchived(machine), mark)
	svc.foldInventory(machine, list)
	return list, changed, err
}

// archivedRow is the row machine's whole list (archivedInventory) has for session sid when its node does not list it:
// its archive record's, found by its key instead of by building the list with every record of the machine. Its fold
// is the caller's (foldSubset).
func (svc *Service) archivedRow(ctx context.Context, machine, sid string) (proto.Session, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, agentArchiveTimeout)
	defer cancel()
	b := &svc.agentArchives
	if err := b.lock(ctx); err != nil { // as archivedSessions: the records last published
		if records := b.snapshot(machine); records != nil {
			row, ok := archiveRowOf(machine, sid, *records)
			return row, ok && !svc.sessionNotes(ctx, machine).Hidden(row), err
		}
		return proto.Session{}, false, err
	}
	defer b.unlock()
	rec, ok, err := svc.readAgentArchive(ctx, machine, sid)
	if !ok {
		return proto.Session{}, false, err
	}
	row := archiveRow(rec)
	return row, !svc.sessionNotes(ctx, machine).Hidden(row), err
}

// archiveRowOf is the row overlayAgentArchives appends for machine's session sid, when records has one.
func archiveRowOf(machine, sid string, records map[string]agentArchive) (proto.Session, bool) {
	rec, ok := records[runtimeListID(machine, sid)]
	if !ok || rec.Session.MachineID != machine {
		return proto.Session{}, false
	}
	return archiveRow(rec), true
}

// archiveRow is a record's row in its machine's list.
func archiveRow(rec agentArchive) proto.Session {
	s := rec.Session.OfflineSession()
	s.Archived = rec.Archived
	s.ArchiveChangedAt = archiveChangedAt(rec.ChangedAt)
	s.SetExplicitArchiveRestore(rec.ExplicitRestore)
	return s
}

// markAgentArchives puts the archive's marks on list's rows, each row's from the newest record among its own id and its
// aliases (rowArchive). It returns the keys of list's rows that have a record,
// and of the ids their conversations went by that have one (proto.Session.Aliases, #8131), in list order, one per
// line: what the rows only the archive has depend on (tailKeys) besides the records. Paseo's conversations were
// listed under their transcripts once, and an archive record kept then repeated the row listed under its own id
// now; the record stays, and is shown again if no row names its id any more.
func markAgentArchives(machine string, list []proto.Session, records map[string]agentArchive, pending map[string]bool, mark uint64) string {
	var listed strings.Builder
	for i := range list {
		rec, ok := rowArchive(machine, list[i], records, &listed)
		if !ok || list[i].Assistant {
			continue
		}
		// A storage timeout must neither reveal unrelated archived rows nor hide
		// new work. The durable restore remains pending until its write succeeds.
		active := rec.active(list[i], mark)
		restoring := len(pending) > 0 && pending[runtimeListID(machine, archiveSessionOf(list[i]))] // under its archive key
		list[i].Archived = rec.Archived && !restoring && !active
		list[i].ArchiveChangedAt = archiveChangedAt(rec.ChangedAt)
		list[i].SetExplicitArchiveRestore(rec.ExplicitRestore)
	}
	return listed.String()
}

func suppressManagedMirrors(machine string, list []proto.Session, records map[string]agentArchive) []proto.Session {
	return agentguard.SuppressManagedMirrors(list, func(yield func(proto.Session) bool) {
		for _, rec := range records {
			s := rec.Session
			if rec.Archived && s.MachineID == machine && s.SourceKind == proto.SourceRuntime && !s.IsSubagent && len(s.Aliases) > 0 &&
				!yield(s.OfflineSession()) {
				return
			}
		}
	})
}

// rowArchive is the record that says whether s, listed on machine, is archived: the newest among those under its own
// id and its aliases, its own on a tie; ok false when there is none. An archive made under an id the conversation went
// by holds for the row listed now (#14395): an Antigravity CLI pane's row, closed since, or a pane's own id an archive
// was kept under before #14520. Activity in the row restores it under the row's archive key (applyArchives), and a
// record under another id stays as it was, as Paseo's do (#8131). listed, when not nil, gets the key of every record
// found, one per line, the aliases' first.
func rowArchive(machine string, s proto.Session, records map[string]agentArchive, listed *strings.Builder) (rec agentArchive, ok bool) {
	for _, alias := range s.Aliases() {
		k := runtimeListID(machine, alias)
		if r, found := records[k]; found {
			if listed != nil {
				listed.WriteString(k)
				listed.WriteByte('\n')
			}
			if !ok || r.ChangedAt.After(rec.ChangedAt) {
				rec, ok = r, true
			}
		}
	}
	own := runtimeListID(machine, s.SessionID)
	if r, found := records[own]; found {
		if listed != nil {
			listed.WriteString(own)
			listed.WriteByte('\n')
		}
		if !ok || !rec.ChangedAt.After(r.ChangedAt) {
			rec, ok = r, true
		}
	}
	return rec, ok
}

// tailKeys are the keys of machine's records that are not among listed (markAgentArchives), sorted: stable
// inventories avoid needless delta/list revisions.
func tailKeys(machine string, records map[string]agentArchive, listed string) []string {
	seen := map[string]bool{}
	for key := range strings.Lines(listed) {
		seen[strings.TrimSuffix(key, "\n")] = true
	}
	var keys []string
	for key, rec := range records {
		if !seen[key] && rec.Session.MachineID == machine {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	return keys
}

// tailFor is machine's archiveTail, kept in b.tails while records (of) and listed are the same. The gate is held.
func (b *agentArchiveBook) tailFor(machine string, of *map[string]agentArchive, records map[string]agentArchive, listed string) archiveTail {
	if t, ok := b.tails[machine]; ok && t.records == of && t.listed == listed {
		return t
	}
	t := archiveTail{records: of, listed: listed, keys: tailKeys(machine, records, listed)}
	t.restored, t.archived = splitTail(records, t.keys)
	if b.tails == nil {
		b.tails = map[string]archiveTail{}
	}
	b.tails[machine] = t
	return t
}

// apart is the whole list told apart (Hello.ArchivedApart, #6836): the rows the apps see, in the order the whole list
// has them (the list's own rows, then the archive's restored rows), and the archived ones (archivedPart).
// It consumes the decorated list, keeping the archived rows in its array and sizing the visible list once.
func (a archiveApplied) apart() ([]proto.Session, archivedPart) {
	part := archivedPart{rows: []proto.Session{}, records: a.records, keys: a.archived, of: a.of, listed: a.listed}
	archived := func(i int) bool { return a.list[i].Archived && !a.list[i].Assistant }
	visible := 0
	for i := range a.list {
		if !archived(i) {
			visible++
		}
	}
	shown := a.list
	if visible != len(a.list) {
		shown = make([]proto.Session, 0, visible+len(a.restored))
		part.rows = a.list[:0]
		for i := range a.list {
			if archived(i) {
				part.rows = append(part.rows, a.list[i])
			} else {
				shown = append(shown, a.list[i])
			}
		}
		clear(a.list[len(part.rows):])
	} else {
		shown = slices.Grow(shown, len(a.restored))
	}
	for _, key := range a.restored {
		shown = append(shown, archiveRow(a.records[key]))
	}
	return shown, part
}

// archivedPart is a machine's archived rows told apart: the rows of its node's list marked archived (rows, in list
// order), and the keys of the archive's own archived rows (keys, sorted), made into rows only when they are told
// (tellArchived). of and listed are what keys were made for (archiveTail).
type archivedPart struct {
	rows    []proto.Session
	records map[string]agentArchive
	keys    []string
	of      *map[string]agentArchive
	listed  string
}

type sessionArchiveStore interface {
	SessionArchive(context.Context, string, string) (managerstore.SessionArchive, bool, error)
	SessionArchives(context.Context, string) ([]managerstore.SessionArchive, error)
	PutSessionArchives(context.Context, []managerstore.SessionArchive, *managerstore.NativeSessionArchive) error
	NativeSessionArchive(context.Context, string, string) (managerstore.NativeSessionArchive, bool, error)
	NativeSessionArchives(context.Context, string, []string) ([]managerstore.NativeSessionArchive, error)
	NativeSessionArchiveWork(context.Context, string) ([]managerstore.NativeArchiveWork, error)
	PutNativeSessionArchive(context.Context, managerstore.NativeSessionArchive) error
}

var _ sessionArchiveStore = (*managerstore.Store)(nil)

func (svc *Service) archiveStore() sessionArchiveStore {
	if svc.store == nil {
		return nil
	}
	store, _ := svc.store().(sessionArchiveStore)
	return store
}

func runtimeListID(machine, session string) string {
	raw, _ := json.Marshal([2]string{machine, session})
	return string(raw)
}

// decorated applies manager-owned archive visibility to its final agent states.
func (svc *Service) decorated(machine string) []proto.Session {
	list, _, err := svc.archivedInventory(context.Background(), machine)
	if err != nil {
		svc.logf("load agent archives: %v", err)
	}
	return list
}

// decoratedInto is decorated with the machine's rows copied into buf's array instead of a new one (liveLoop's own
// list of the machine from its last round, fleetInputsInto). The node's rows overwrite the array's whole before they
// are decorated, so nothing of its last decoration stays; the list returned is buf's array unless it outgrew it. Its
// rows are folded as archivedInventory folds them, and the fold is kept for the machine the same way.
func (svc *Service) decoratedInto(machine string, buf []proto.Session) []proto.Session {
	mark := svc.archiveMark() // before the list is read, as archivedInventory
	list := buf[:0]
	if svc.devs != nil {
		list, _ = svc.devs.AppendSessions(list, machine)
	}
	list, _, err := svc.archivedSessions(context.Background(), machine, svc.decorateInventory(machine, list, true), mark)
	svc.foldInventory(machine, list)
	if err != nil {
		svc.logf("load agent archives: %v", err)
	}
	return list
}

func (svc *Service) listArchivedSessions(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), agentArchiveTimeout)
	defer cancel()
	mid := r.URL.Query().Get("machine_id")
	if mid != "" {
		if m, ok := svc.fleetMachine(mid); !ok {
			apierr.Write(w, http.StatusNotFound, i18n.Err("devices-api.unknown_machine"))
			return
		} else {
			mid = m.ID
		}
	}
	out := []proto.Session{}
	ext := r.Header.Get(RoleHeader) == roleExtension // never a conversation of a space hidden from extensions
	for _, m := range svc.fleetMachines() {
		if mid != "" && mid != m.ID {
			continue
		}
		list, changed, err := svc.archivedInventory(ctx, m.ID)
		if err != nil {
			apierr.Write(w, http.StatusInternalServerError, i18n.Err("hub-agent_archives.storage"))
			return
		}
		if changed {
			svc.publishList(m.ID)
		}
		first := len(out)
		var ids []string
		for _, row := range list {
			if row.Archived && !row.Assistant && (!row.HiddenByDirectory() || r.URL.Query().Get("include_hidden") == "1") && !(ext && svc.extensionHides(ctx, runSpace(row))) {
				slim := agentguard.ArchiveSnapshot(row)
				slim.Space = row.Space
				slim.Archived = true
				slim.ArchiveChangedAt = row.ArchiveChangedAt
				slim.Manager = svc.id
				slim.SetExplicitArchiveRestore(row.ExplicitArchiveRestore())
				out = append(out, slim)
				ids = append(ids, archiveSessionOf(row))
			}
		}
		views := svc.nativeArchiveViews(ctx, m.ID, ids)
		for i, id := range ids {
			out[first+i].NativeArchive = views[id]
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].UpdatedAt.Equal(out[j].UpdatedAt) {
			return runtimeListID(out[i].MachineID, out[i].SessionID) < runtimeListID(out[j].MachineID, out[j].SessionID)
		}
		return out[i].UpdatedAt.After(out[j].UpdatedAt)
	})
	apierr.WriteJSON(w, map[string]any{"sessions": out})
}

// agentArchiveError is a refusal of an archive operation: the HTTP status and code the apps get, and its message.
type agentArchiveError struct {
	status int
	code   string
	err    error
}

func (e *agentArchiveError) Error() string { return e.err.Error() }
func (e *agentArchiveError) Unwrap() error { return e.err }

func archiveRefusal(status int, code string, err error) error {
	return &agentArchiveError{status: status, code: code, err: err}
}

// writeAgentArchiveError answers an archive operation's error: its refusal, else a storage failure.
func (svc *Service) writeAgentArchiveError(w http.ResponseWriter, err error) {
	var refusal *agentArchiveError
	if errors.As(err, &refusal) {
		apierr.WriteCode(w, refusal.status, refusal.code, refusal.err)
		return
	}
	svc.logf("agent archive: %v", err)
	apierr.Write(w, http.StatusInternalServerError, i18n.Err("hub-agent_archives.storage"))
}

// agentArchiveTarget is machine mid's session sid as the archive sees it (the overlay applied), with the canonical
// machine id; a refusal when there is no such machine or session, or it is an assistant conversation (those archive
// in their own API). Every other agent, whatever its runtime, archives the same way.
func (svc *Service) agentArchiveTarget(ctx context.Context, mid, sid string) (proto.Session, error) {
	m, ok := svc.fleetMachine(mid)
	if !ok {
		return proto.Session{}, archiveRefusal(http.StatusNotFound, "", i18n.Err("devices-api.unknown_machine"))
	}
	list, _, err := svc.archivedInventory(ctx, m.ID)
	if err != nil {
		return proto.Session{}, err
	}
	for _, row := range list {
		if row.SessionID != sid {
			continue
		}
		if row.Assistant {
			return proto.Session{}, archiveRefusal(http.StatusBadRequest, "", i18n.Err("hub-agent_archives.unsupported"))
		}
		row.MachineID = m.ID
		return row, nil
	}
	return proto.Session{}, archiveRefusal(http.StatusNotFound, "", i18n.Err("hub-deleted_sessions.unknown"))
}

// setAgentArchive archives (or restores) machine mid's session sid: the one way every caller changes an agent's
// archive state (the apps' routes, "Archive and close", the assistant's tools). A busy session is refused (409).
// The record is the manager's; the session's source stays as it is.
func (svc *Service) setAgentArchive(ctx context.Context, mid, sid string, archived bool) (proto.Session, error) {
	ctx, cancel := context.WithTimeout(ctx, agentArchiveTimeout)
	defer cancel()
	row, err := svc.agentArchiveTarget(ctx, mid, sid)
	if err != nil {
		return row, err
	}
	if archived && agentArchiveBusy(row) {
		return row, archiveBusyRefusal(row, false)
	}
	changedAt, err := svc.noteAgentArchiveAt(ctx, row, archived, time.Time{})
	if err != nil {
		return row, err
	}
	row.ArchiveChangedAt = archiveChangedAt(changedAt)
	svc.publishList(row.MachineID)
	return row, nil
}

func (svc *Service) setAgentSessionArchive(w http.ResponseWriter, r *http.Request, mid string, archived bool) {
	if !fullRole(r) {
		apierr.Write(w, http.StatusForbidden, i18n.Err("hub-agent_archives.forbidden"))
		return
	}
	if archived && r.URL.Query().Get("force") == "1" {
		if err := svc.forceArchiveConfirmation(r.Context(), mid, r.PathValue("sid")); err != nil {
			svc.writeAgentArchiveError(w, err)
			return
		}
		apierr.WriteJSON(w, map[string]any{"ok": true, "archived": true, "close": map[string]any{"closed": true, "outcome": archiveCloseClosed}})
		return
	}
	if archived && r.URL.Query().Get("close") == "1" {
		svc.archiveAndCloseHTTP(w, r, mid)
		return
	}
	ctx, sid := r.Context(), r.PathValue("sid")
	var row proto.Session
	var err error
	if raw, ok := svc.rawNodeSession(mid, sid); !archived && ok && !raw.IsDeleted() && !raw.Assistant &&
		svc.sessionDeleted(ctx, mid, sid) && raw.SessionID == sid {
		raw.MachineID = svc.canonical(mid)
		raw.SetExplicitArchiveRestore(true)
		raw.ArchiveChangedAt = archiveChangedAt(svc.sessionNotes(ctx, raw.MachineID).DeletedAt(raw))
		row, err = raw, svc.noteAgentArchive(ctx, raw, false)
		if err == nil {
			svc.publishList(row.MachineID)
		}
	} else {
		row, err = svc.setAgentArchive(ctx, mid, sid, archived)
	}
	if err != nil {
		svc.writeAgentArchiveError(w, err)
		return
	}
	apierr.WriteJSON(w, map[string]any{"ok": true, "native": svc.nativeArchiveAwaited(r.Context(), row.MachineID, archiveSessionOf(row))}) // agent_archive_native.go
}

func (svc *Service) noteAgentArchive(ctx context.Context, s proto.Session, archived bool) error {
	_, err := svc.noteAgentArchiveAt(ctx, s, archived, time.Time{})
	return err
}

// nextAgentArchiveChangedAt returns the next per-session archive generation. The archive gate serializes callers;
// using the persisted previous marker keeps it strictly increasing when the wall clock repeats or moves backwards.
func nextAgentArchiveChangedAt(previous time.Time) time.Time {
	now := time.Now().UTC()
	if !now.After(previous) {
		return previous.Add(time.Nanosecond)
	}
	return now
}

// noteAgentArchiveAt also returns the generation it wrote: a close started for this archive must complete only for
// that same generation, not for a restore or re-archive written while its node call was out.
func (svc *Service) noteAgentArchiveAt(ctx context.Context, s proto.Session, archived bool, closedAt time.Time) (time.Time, error) {
	if archived {
		release, ok := svc.agentInputs.TryLock([2]string{svc.canonical(s.MachineID), archiveSessionOf(s)})
		if !ok {
			return time.Time{}, archiveBusyRefusal(s, false)
		}
		defer release()
	}
	ctx, cancel := context.WithTimeout(ctx, agentArchiveTimeout)
	defer cancel()
	b := &svc.agentArchives
	if err := b.lock(ctx); err != nil {
		return time.Time{}, err
	}
	defer b.unlock()
	snapshot := archiveSummary(s)
	snapshot.SessionID = archiveSessionOf(s) // a pane's row: its conversation's own id
	key := runtimeListID(s.MachineID, snapshot.SessionID)
	rec, _, err := svc.readAgentArchive(ctx, s.MachineID, snapshot.SessionID)
	if err != nil {
		return time.Time{}, err
	}
	previous := rec.ChangedAt
	if s.ExplicitArchiveRestore() && s.ArchiveChangedAt != nil && s.ArchiveChangedAt.After(previous) {
		previous = *s.ArchiveChangedAt
	}
	changedAt := nextAgentArchiveChangedAt(previous)
	next := agentArchive{Session: snapshot, Archived: archived, ChangedAt: changedAt, ClosedAt: closedAt, ExplicitRestore: s.ExplicitArchiveRestore() || rec.ExplicitRestore}
	wish := newNativeArchiveWish(s.MachineID, snapshot.SessionID, archived)
	if err := svc.saveAgentArchivesLocked(ctx, s.MachineID, map[string]agentArchive{key: next}, &wish); err != nil {
		return time.Time{}, err
	}
	delete(b.pending, key)
	return changedAt, nil
}

func (svc *Service) agentArchiveRoutes() {
	svc.handle("GET /api/v1/sessions/archived", svc.listArchivedSessions)
	svc.handle("POST /api/v1/sessions/{mid}/{sid}/archive", func(w http.ResponseWriter, r *http.Request) {
		svc.setAgentSessionArchive(w, r, r.PathValue("mid"), true)
	})
	svc.handle("POST /api/v1/sessions/{mid}/{sid}/unarchive", func(w http.ResponseWriter, r *http.Request) {
		svc.setAgentSessionArchive(w, r, r.PathValue("mid"), false)
	})
}

// archiveChangedAt is a record's change time as a session carries it (proto.Session.ArchiveChangedAt): nil for none.
func archiveChangedAt(t time.Time) *time.Time {
	if t.IsZero() {
		return nil
	}
	return &t
}
