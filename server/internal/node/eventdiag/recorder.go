package eventdiag

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

const (
	recentLimit  = 8
	excerptLimit = 2048
	logLimit     = 512 * 1024
)

type Clock interface{ Now() time.Time }

type Dependencies struct {
	Clock   Clock
	Logf    func(string, ...any)
	RootDir string
}

// Observation describes one unhandled native event or failed decode for a session.
type Observation struct {
	SessionID  string
	Harness    string
	TurnID     string
	EventKind  string
	Reason     string
	RawExcerpt string
}

type Recorder struct {
	clock   Clock
	logf    func(string, ...any)
	dir     string
	mu      sync.Mutex
	session map[string]*proto.SessionDiagnostics
}

func New(deps Dependencies) *Recorder {
	return &Recorder{
		clock: deps.Clock, logf: deps.Logf,
		dir:     filepath.Join(deps.RootDir, "diagnostics", "unhandled-events"),
		session: make(map[string]*proto.SessionDiagnostics),
	}
}

// Record returns the notice to publish and the diagnostics to attach to the session.
// The caller assigns the item's transcript ID and sequence.
func (r *Recorder) Record(obs Observation) (proto.Item, *proto.SessionDiagnostics) {
	r.mu.Lock()
	sample := proto.UnhandledEventSample{
		At:        r.clock.Now().UTC(),
		Harness:   scrub(obs.Harness),
		TurnID:    scrub(obs.TurnID),
		EventKind: scrub(obs.EventKind),
		Reason:    scrub(obs.Reason),
		Excerpt:   scrub(obs.RawExcerpt),
	}
	name := sessionFilename(obs.SessionID)
	err := r.appendSample(name, sample)
	d := r.session[obs.SessionID]
	if d == nil {
		d = &proto.SessionDiagnostics{Recent: make([]proto.UnhandledEventSample, 0, recentLimit)}
		r.session[obs.SessionID] = d
	}
	d.UnhandledCount++
	d.LastEventKind, d.LastReason, d.LastAt = sample.EventKind, sample.Reason, sample.At
	if err == nil {
		d.LogPath = filepath.Join(r.dir, name)
	}
	if len(d.Recent) == recentLimit {
		copy(d.Recent, d.Recent[1:])
		d.Recent = d.Recent[:recentLimit-1]
	}
	d.Recent = append(d.Recent, sample)
	snapshot := clone(d)
	r.mu.Unlock()

	// The logger may itself read the diagnostics.
	session := strings.TrimSuffix(name, ".jsonl")
	r.logf("eventdiag: harness=%s session=%s kind=%s reason=%s", singleLine(sample.Harness), session, singleLine(sample.EventKind), singleLine(sample.Reason))
	if err != nil {
		r.logf("eventdiag: session=%s: could not write diagnostics", session)
	}

	return proto.Item{
		TS:   sample.At,
		Kind: proto.KindNotice,
		Role: "system",
		Facets: &proto.ItemFacets{
			TurnID: obs.TurnID,
			Native: &proto.NativeRef{Agent: sample.Harness, Type: sample.EventKind},
			Notice: &proto.NoticeFacet{
				Code:     proto.NoticeCodeUnknownEvent,
				Severity: proto.NoticeSeverityWarning,
				Args:     map[string]string{"harness": sample.Harness, "event": sample.EventKind, "reason": sample.Reason, "path": snapshot.LogPath},
			},
		},
	}, snapshot
}

func (r *Recorder) Snapshot(sessionID string) *proto.SessionDiagnostics {
	r.mu.Lock()
	defer r.mu.Unlock()
	return clone(r.session[sessionID])
}

func clone(d *proto.SessionDiagnostics) *proto.SessionDiagnostics {
	if d == nil {
		return nil
	}
	copy := *d
	copy.Recent = slices.Clone(d.Recent)
	return &copy
}

// Unsafe names get a separate namespace that cannot collide with a literal session ID.
func sessionFilename(id string) string {
	if len(id) <= 128 && filepath.IsLocal(id) && strings.IndexFunc(id, func(c rune) bool {
		return !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_')
	}) < 0 {
		return id + ".jsonl"
	}
	digest := sha256.Sum256([]byte(id))
	return "~" + hex.EncodeToString(digest[:]) + ".jsonl"
}

func singleLine(s string) string {
	return strings.Map(func(c rune) rune {
		if c < ' ' || c == 0x7f {
			return ' '
		}
		return c
	}, s)
}

func (r *Recorder) appendSample(name string, sample proto.UnhandledEventSample) (err error) {
	line, err := json.Marshal(sample)
	if err != nil {
		return err
	}
	line = append(line, '\n')
	if err := os.MkdirAll(r.dir, 0700); err != nil {
		return err
	}
	dir, err := os.OpenRoot(r.dir)
	if err != nil {
		return err
	}
	defer dir.Close()
	f, err := dir.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, f.Close()) }()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() {
		return fmt.Errorf("diagnostic log %q is not a regular file", name)
	}
	size := info.Size()
	if size+int64(len(line)) > logLimit {
		if err := f.Truncate(0); err != nil {
			return err
		}
		size = 0
	}
	if _, err := f.Write(line); err != nil {
		return errors.Join(err, f.Truncate(size))
	}
	return nil
}

func clipUTF8(s string, limit int) string {
	if len(s) <= limit {
		return s
	}
	for !utf8.RuneStart(s[limit]) {
		limit--
	}
	return s[:limit]
}
