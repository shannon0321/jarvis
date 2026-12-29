package todoread

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

const maxTrackedReads = 4096

// ShortNotesRunes: notes no longer than the one line that would stand for them are shown as they are.
const ShortNotesRunes = 100

// NotesMode is how a todo_get read shows a to-do's notes.
type NotesMode int

const (
	NotesFull    NotesMode = iota // the notes (an unsupervised to-do's cut at 4000 characters, as ever)
	NotesFolded                   // one line: their size, unchanged since this reader last received them
	NotesOmitted                  // one line: their size and how to read them (the default)
)

// ReadStore keeps read marks across manager restarts (*managerstore.Store).
type ReadStore interface {
	TodoRead(ctx context.Context, session, todoID string) (managerstore.TodoRead, bool, error)
	PutTodoRead(ctx context.Context, session, todoID string, r managerstore.TodoRead) error
	CompactTodoReads(ctx context.Context, session string) error
}

// NotesRead is what one todo_get asks of a to-do's notes.
type NotesRead struct {
	Session, TodoID string // Session: the reader's machine and session ("": not tracked)
	SpecRev         int
	Notes           string
	Include         bool // include_notes=true: whole
	ForceFull       bool // a specification change the reader, its supervisor, has not read: always whole
}

type readKey struct {
	session string
	todoID  string
}

type readMark struct {
	specRev   int
	notesHash string
	compacted bool
}

// ReadTracker remembers which (spec_rev, notes) each reader last received through todo_get, so that a read that leaves
// them out says when the reader has them already. Marks are kept in store when there is one, so they outlive a manager
// restart, and are flagged by a compaction of the reader's context.
type ReadTracker struct {
	mu    sync.Mutex
	marks map[readKey]readMark
}

func notesHash(notes string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(notes)))
	return hex.EncodeToString(sum[:])
}

// storeSession is session as a stored key: the store takes no NUL.
func storeSession(session string) string { return strings.ReplaceAll(session, "\x00", "/") }

func (r *ReadTracker) mark(ctx context.Context, store ReadStore, session, todoID string) (readMark, bool) {
	k := readKey{session: session, todoID: todoID}
	r.mu.Lock()
	m, ok := r.marks[k]
	r.mu.Unlock()
	if ok || store == nil {
		return m, ok
	}
	row, ok, err := store.TodoRead(ctx, storeSession(session), todoID)
	if err != nil || !ok {
		return readMark{}, false
	}
	m = readMark{specRev: row.SpecRev, notesHash: row.NotesHash, compacted: row.Compacted}
	r.put(k, m)
	return m, true
}

func (r *ReadTracker) put(k readKey, m readMark) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.marks == nil || len(r.marks) >= maxTrackedReads {
		r.marks = make(map[readKey]readMark)
	}
	r.marks[k] = m
}

// Mode is how read q shows its notes: whole when the reader asks (include_notes=true), when they are short, or when
// the reader is the supervisor and a specification change it has not read is in them (ForceFull: the read marks the
// specification read, which task_review requires). Otherwise one line, which says when this reader already received
// them unchanged (not before its context was compacted).
func (r *ReadTracker) Mode(ctx context.Context, store ReadStore, q NotesRead) NotesMode {
	notes := strings.TrimSpace(q.Notes)
	if q.Include || q.ForceFull || utf8.RuneCountInString(notes) <= ShortNotesRunes {
		return NotesFull
	}
	if q.Session != "" && q.TodoID != "" {
		if m, ok := r.mark(ctx, store, q.Session, q.TodoID); ok && !m.compacted && m.specRev == q.SpecRev && m.notesHash == notesHash(notes) {
			return NotesFolded
		}
	}
	return NotesOmitted
}

// Record stores that session just received to-do todoID's notes at specRev whole.
func (r *ReadTracker) Record(ctx context.Context, store ReadStore, session, todoID string, specRev int, notes string, at time.Time) {
	if session == "" || todoID == "" || strings.TrimSpace(notes) == "" {
		return
	}
	m := readMark{specRev: specRev, notesHash: notesHash(notes)}
	r.put(readKey{session: session, todoID: todoID}, m)
	if store != nil {
		_ = store.PutTodoRead(ctx, storeSession(session), todoID, managerstore.TodoRead{SpecRev: m.specRev, NotesHash: m.notesHash, ReadAt: at.UTC()})
	}
}

// Refresh follows session's own todo_update of to-do todoID to specRev and notes: a reader that wrote the notes, or had
// read the ones before (before) unchanged, has the current ones and does not get them again on its next read.
func (r *ReadTracker) Refresh(ctx context.Context, store ReadStore, session, todoID, before string, specRev int, notes string, wrote bool, at time.Time) {
	if session == "" || todoID == "" {
		return
	}
	if !wrote {
		m, ok := r.mark(ctx, store, session, todoID)
		if !ok || m.compacted || m.notesHash != notesHash(before) || strings.TrimSpace(before) != strings.TrimSpace(notes) {
			return
		}
	}
	r.Record(ctx, store, session, todoID, specRev, notes, at)
}

// Compacted keeps session's marks but flags them as made before its context was compacted: notes it read before are
// no longer said to be unchanged since it read them.
func (r *ReadTracker) Compacted(ctx context.Context, store ReadStore, session string) {
	if session == "" {
		return
	}
	r.mu.Lock()
	for k, m := range r.marks {
		if k.session == session {
			m.compacted = true
			r.marks[k] = m
		}
	}
	r.mu.Unlock()
	if store != nil {
		_ = store.CompactTodoReads(ctx, storeSession(session))
	}
}

// InlineCriterionProofs maps each criterion text to its trimmed inline evidence from done_when.
func InlineCriterionProofs(criteria []managerstore.TodoCriterion) map[string]string {
	if len(criteria) == 0 {
		return nil
	}
	out := make(map[string]string, len(criteria))
	for _, c := range criteria {
		if ev := strings.TrimSpace(c.Evidence); ev != "" {
			out[c.Criterion] = ev
		}
	}
	return out
}
