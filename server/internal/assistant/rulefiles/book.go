// Package rulefiles keeps a directory's AGENTS.md stable while a conversation has those rules loaded.
//
// The owner's About me notes and reply language are part of those files. Rewriting them in the middle of a long
// conversation invalidates the prompt cache (and restarts Claude Code). While a conversation of a directory has a long
// context cached, disk files stay frozen at what it loaded; changes reach running conversations immediately via a one-off
// receipt-backed context block (Notice), and disk files catch up once every such conversation has compacted, ended, gone
// quiet or is about to go on in a new native segment (Notice, Render, Reloaded).
package rulefiles

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// settingKey is where the book lives in the assistant's store, so a restart of the manager keeps the files as they are
// for as long as their conversations live.
const settingKey = "assistant.rule_files"

// ReceiptID names the one-off block among assistant.context's receipts: the node sends it back once the message that
// carried the block is on its way.
const ReceiptID = "rule_change"

const (
	cacheLife = time.Hour // how long a provider keeps a context cached, at most
	// longContext: a shorter one costs less to send again than the change costs told to every conversation and segment
	// that starts while the files stay old.
	longContext = 200_000
)

// Cached: conversation c has a long context that its provider still has cached, or it cannot be told that it has not.
func Cached(c proto.Session, now time.Time) bool {
	short := c.ContextTokens > 0 && c.ContextTokens < longContext
	quiet := !c.AtWork() && !c.UpdatedAt.IsZero() && now.Sub(c.UpdatedAt) >= cacheLife
	return !short && !quiet
}

// Values are what the rule files say that can change while a conversation runs.
type Values struct {
	Notes         string `json:"notes,omitempty"` // About me, trimmed
	NotesRevision uint64 `json:"notes_revision,omitempty"`
	Language      string `json:"language,omitempty"` // the reply language as the rules render it ("" is Chinese)
	Fixed         bool   `json:"fixed,omitempty"`    // the language is the owner's setting, not the interface's
}

func (v Values) digest() string {
	b, _ := json.Marshal(v)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:8])
}

// Store is the part of the assistant's store the book uses.
type Store interface {
	Setting(ctx context.Context, key string, out any) (bool, error)
	PutSetting(ctx context.Context, key string, v any) error
}

// Dependencies of New.
type Dependencies struct {
	// Store may be nil, or return nil: the book then lives in memory only.
	Store func() Store
	// Alive says whether conversation session of machine still exists (not ended or archived), and whether a rewrite of
	// its rules would cost it: a long context, cached at its provider and not about to be left, sent once more. It answers
	// true when it cannot tell.
	Alive func(ctx context.Context, machine, session string) (exists, cached bool)
	// Fresh says whether the next message of conversation session is the first of a new native segment, which read the
	// files as it started. nil: never.
	Fresh func(machine, session string) bool
	Logf  func(string, ...any)
}

// entry is one prepared directory.
type entry struct {
	// Kept is what the directory's files say; nil until known, and after Release (the next write takes the settings).
	Kept *Values `json:"kept,omitempty"`
	// Sessions are the live conversations that loaded the files, each with what it holds and whether it was compacted
	// since the files were written.
	Sessions map[string]*member `json:"sessions,omitempty"`
}

// member is one live conversation of a directory. It holds what it was Told last, else what the files said when its
// context began: Loaded, once they were rewritten since, or what Kept says. The texts are only compared, so it notes
// their digests.
type member struct {
	Loaded    *digests `json:"loaded_digests,omitempty"`
	Told      *digests `json:"told_digests,omitempty"`
	Compacted bool     `json:"compacted,omitempty"`
}

// digests are Values as they are compared.
type digests struct {
	NotesSHA string `json:"notes_sha"`
	Language string `json:"language"`
	Fixed    bool   `json:"fixed"`
}

func (v Values) digests() *digests {
	return &digests{NotesSHA: assistantwire.InstructionSHA(v.Notes), Language: v.Language, Fixed: v.Fixed}
}

// Book is the bookkeeping of every prepared directory, keyed by machine and directory.
type Book struct {
	deps Dependencies

	mu       sync.Mutex
	loaded   bool
	dirs     map[string]*entry
	rendered map[string]Values // what Render last gave a directory: Wrote keeps it
	offered  map[string]Values // session key: the values of the block Notice last handed out

	pmu   sync.Mutex
	given map[string]Given // what each directory's node was last given (given.go)
}

// New makes an empty book; it reads the store on first use.
func New(deps Dependencies) *Book {
	if deps.Logf == nil {
		deps.Logf = func(string, ...any) {}
	}
	return &Book{deps: deps, dirs: map[string]*entry{}, rendered: map[string]Values{}, offered: map[string]Values{}, given: map[string]Given{}}
}

func dirKey(machine, dir string) string { return machine + "\x00" + dir }

// load reads the store once; b.mu is held. A failed read leaves the book unloaded, to be read again.
func (b *Book) load(ctx context.Context) {
	if b.loaded {
		return
	}
	var st Store
	if b.deps.Store != nil {
		st = b.deps.Store()
	}
	if st == nil {
		b.loaded = true
		return
	}
	var raw json.RawMessage
	found, err := st.Setting(ctx, settingKey, &raw)
	if err == nil && found {
		err = b.decode(raw)
	}
	if err != nil {
		b.deps.Logf("assistant: rule files: read: %v", err)
		return
	}
	b.loaded = true
}

// record is one directory of the stored document, a JSON array of them. The array carries machine and directory as
// fields of their own: the book's keys join them with a NUL character, which PostgreSQL's jsonb does not take in a
// document.
type record struct {
	Machine string `json:"machine"`
	Dir     string `json:"dir"`
	entry
}

// decode takes the stored document into b.dirs. A document of the shape before the array (an object keyed by machine
// and directory) is read as it is: none that holds an entry can have been stored, but an empty one was.
func (b *Book) decode(raw json.RawMessage) error {
	if trimmed := bytes.TrimSpace(raw); len(trimmed) > 0 && trimmed[0] == '{' {
		var old map[string]*entry
		if err := json.Unmarshal(raw, &old); err != nil {
			return err
		}
		maps.Copy(b.dirs, old)
		return nil
	}
	var list []record
	if err := json.Unmarshal(raw, &list); err != nil {
		return err
	}
	for _, r := range list {
		e := r.entry
		b.dirs[dirKey(r.Machine, r.Dir)] = &e
	}
	return nil
}

// document is what save stores: the directories as records, in key order.
func (b *Book) document() []record {
	list := make([]record, 0, len(b.dirs))
	for _, k := range slices.Sorted(maps.Keys(b.dirs)) {
		machine, dir, _ := strings.Cut(k, "\x00")
		list = append(list, record{Machine: machine, Dir: dir, entry: *b.dirs[k]})
	}
	return list
}

// save writes the book; b.mu is held.
func (b *Book) save(ctx context.Context) {
	if b.deps.Store == nil {
		return
	}
	if st := b.deps.Store(); st != nil {
		if err := st.PutSetting(ctx, settingKey, b.document()); err != nil {
			b.deps.Logf("assistant: rule files: save: %v", err)
		}
	}
}

func (b *Book) entry(key string) *entry {
	e := b.dirs[key]
	if e == nil {
		e = &entry{}
		b.dirs[key] = e
	}
	return e
}

// Render returns what dir's files on machine should say: what they said when a live conversation loaded them while one
// has them cached, else current. The second result says whether a live conversation holds that rendering. One that lives
// without holding stays known, and is owed the change when it goes on (Wrote, Notice).
func (b *Book) Render(ctx context.Context, machine, dir string, current Values) (Values, bool) {
	key := dirKey(machine, dir)
	b.mu.Lock()
	b.load(ctx)
	var ids []string
	if e := b.dirs[key]; e != nil {
		ids = slices.Collect(maps.Keys(e.Sessions))
	}
	b.mu.Unlock()
	var gone []string
	held := false
	for _, id := range ids { // a node call: not under the lock
		exists, cached := true, true
		if b.deps.Alive != nil {
			exists, cached = b.deps.Alive(ctx, machine, id)
		}
		if !exists {
			gone = append(gone, id)
		}
		held = held || exists && cached
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	out := current
	if e := b.dirs[key]; e != nil {
		for _, id := range gone {
			delete(e.Sessions, id)
		}
		if len(gone) > 0 {
			if len(e.Sessions) == 0 {
				delete(b.dirs, key)
			} else if e.allCompacted() {
				e.release()
			}
			b.save(ctx)
		}
		if held = held && len(e.Sessions) > 0 && e.Kept != nil; held {
			out = *e.Kept
		}
	}
	b.rendered[key] = out
	return out, held
}

// Wrote notes that dir's files on machine now say what Render last gave.
func (b *Book) Wrote(ctx context.Context, machine, dir string) {
	key := dirKey(machine, dir)
	b.mu.Lock()
	defer b.mu.Unlock()
	b.load(ctx)
	v, ok := b.rendered[key]
	if e := b.entry(key); ok && (e.Kept == nil || *e.Kept != v) {
		// Preserve what already-running conversations read before changing the baseline for new ones.
		for _, m := range e.Sessions {
			if m.Loaded == nil && e.Kept != nil {
				m.Loaded = e.Kept.digests()
			}
			m.Compacted = false
		}
		e.Kept = &v
		b.save(ctx)
	}
}

// allCompacted: the directory has live conversations and every one was compacted since its files were written, so
// none still holds them.
func (e *entry) allCompacted() bool {
	for _, m := range e.Sessions {
		if !m.Compacted {
			return false
		}
	}
	return len(e.Sessions) > 0
}

// release ends the hold on e: the next write takes the settings as they are, and no conversation is owed a block about
// what its files said before; b.mu is held.
func (e *entry) release() {
	e.Kept = nil
	for _, m := range e.Sessions {
		*m = member{}
	}
}

// Notice is the one-off block conversation session of dir owes for current, when its files say something else (what
// they said when it loaded them, or what a block told it before), with the receipt the node returns once it is
// delivered; with compacted the conversation counts as caught up, and the hold on the directory ends once all are. It also notes the conversation as one
// that holds the files.
func (b *Book) Notice(ctx context.Context, machine, dir, session string, current Values, compacted bool) (string, assistantwire.ViewErrorReceipt, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.load(ctx)
	e := b.entry(dirKey(machine, dir))
	dirty := false
	m, known := e.Sessions[session]
	if !known {
		if e.Sessions == nil {
			e.Sessions = map[string]*member{}
		}
		m, dirty = &member{}, true
		e.Sessions[session] = m
	}
	if compacted && !m.Compacted {
		m.Compacted, dirty = true, true
	}
	holds := cmp.Or(m.Told, m.Loaded)
	if b.deps.Fresh != nil && b.deps.Fresh(machine, session) {
		holds = m.Told
	}
	if holds == nil && e.Kept != nil {
		holds = e.Kept.digests()
	}
	if compacted && e.allCompacted() { // each conversation's summary reads the files again: they take the settings
		e.release()
		dirty = true
	}
	if dirty {
		b.save(ctx)
	}
	// Only Wrote knows what the files say. Without it the hold ended and they could not be written since (a local change
	// in the way): the conversation gets the settings as they are.
	notes, language := true, current.Language != ""
	if holds != nil {
		now := current.digests()
		notes, language = now.NotesSHA != holds.NotesSHA, now.Language != holds.Language || now.Fixed != holds.Fixed
	}
	if !notes && !language {
		return "", assistantwire.ViewErrorReceipt{}, false
	}
	b.offered[dirKey(machine, session)] = current
	text := prompts.RenderAssistantRuleChange(prompts.AssistantRuleChange{Notes: current.Notes, NotesChanged: notes,
		Language: current.Language, LanguageChanged: language})
	return text, assistantwire.ViewErrorReceipt{ItemID: ReceiptID, Digest: current.digest()}, true
}

// ReleaseSession drops a replaced or closed session from every directory's hold so a replacement Main chat
// immediately writes and reads the current About me rules from disk instead of inheriting the old session's hold.
func (b *Book) ReleaseSession(ctx context.Context, session string) {
	if session == "" {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	b.load(ctx)
	changed := false
	for key, e := range b.dirs {
		if _, ok := e.Sessions[session]; !ok {
			continue
		}
		delete(e.Sessions, session)
		changed = true
		if len(e.Sessions) == 0 {
			delete(b.dirs, key)
		} else if e.allCompacted() {
			e.release()
		}
	}
	if changed {
		b.save(ctx)
	}
}

// Reloaded: conversation session has gone on in a new native segment, which read the files as it started. Not before that
// segment took its first turn (Fresh): until then the one before it can go on instead, and it holds what it loaded.
func (b *Book) Reloaded(ctx context.Context, session string) {
	b.forget(ctx, session, func(m *member) bool {
		hadLoaded := m.Loaded != nil
		m.Loaded = nil
		return hadLoaded
	})
}

// ContextLost: conversation session no longer holds a block it was told, only what its rule files said when its context
// began. It is owed the block again while they say something else than the settings.
func (b *Book) ContextLost(ctx context.Context, session string) {
	b.forget(ctx, session, func(m *member) bool {
		hadTold := m.Told != nil
		m.Told = nil
		return hadTold
	})
}

func (b *Book) forget(ctx context.Context, session string, clear func(*member) bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.load(ctx)
	held := false
	for _, e := range b.dirs {
		if m := e.Sessions[session]; m != nil && clear(m) {
			held = true
		}
	}
	if held {
		b.save(ctx)
	}
}

// Delivered takes the block's receipt out of acks, what the node confirms of a message delivered to session: that
// conversation has been told, and is not told again until something changes. It answers the other receipts.
func (b *Book) Delivered(ctx context.Context, machine, session string, acks []assistantwire.ViewErrorReceipt) []assistantwire.ViewErrorReceipt {
	rest := acks[:0:0]
	for _, r := range acks {
		if r.ItemID != ReceiptID {
			rest = append(rest, r)
			continue
		}
		b.mu.Lock()
		b.load(ctx)
		if v, ok := b.offered[dirKey(machine, session)]; ok && v.digest() == r.Digest {
			for _, e := range b.dirs {
				if _, held := e.Sessions[session]; held {
					e.Sessions[session].Told = v.digests()
				}
			}
			b.save(ctx)
		}
		b.mu.Unlock()
	}
	return rest
}
