// Package lifecycle journals compact runtime observations until the manager commits them.
package lifecycle

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strconv"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

const (
	capacity = 8192
	// Keep a quarter of the journal free of repeatable inventory hints.
	inventoryLimit = capacity * 3 / 4
)

// Pressure summarizes a busy interval without logging individual events.
type Pressure struct {
	Depth, Peak, Coalesced, Dropped int
}

type activeTurn struct {
	ID          string    `json:"id"`
	Incarnation string    `json:"incarnation"`
	At          time.Time `json:"at"`
}

type journal struct {
	Stream string                       `json:"stream"`
	First  int64                        `json:"first"`
	Events []proto.LifecycleObservation `json:"events"`
	Open   map[string]activeTurn        `json:"open,omitempty"`
}

type Queue struct {
	mu          sync.Mutex
	path        string
	now         func() time.Time
	state       journal
	dirty       bool
	seen        map[string]bool
	keys        []string
	nextKey     int
	inventory   map[string]inventory
	backgrounds map[string]backgroundInfo
	history     map[string]string
	pressure    Pressure
	nextReport  time.Time
}

func New(path string, now func() time.Time) (*Queue, error) {
	q := &Queue{path: path, now: now, seen: make(map[string]bool, capacity*2)}
	if err := q.load(); err != nil {
		return nil, err
	}
	q.pressure.Peak = len(q.state.Events)
	for _, e := range q.state.Events {
		q.remember(key(e))
	}
	return q, nil
}

func (q *Queue) load() error {
	f, err := os.Open(q.path)
	if err == nil {
		defer f.Close()
		err = json.NewDecoder(io.LimitReader(f, capacity*1536)).Decode(&q.state)
		if err == nil && len(q.state.Stream) == 32 && q.state.First > 0 && len(q.state.Events) <= capacity {
			if q.state.Open == nil {
				q.state.Open = make(map[string]activeTurn)
			}
			return nil
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// A different stream lets the Manager mark any loss even if this file could not be recovered.
	var id [16]byte
	rand.Read(id[:])
	q.state = journal{Stream: hex.EncodeToString(id[:]), First: 1, Open: make(map[string]activeTurn)}
	q.dirty = true
	return q.save()
}

func (q *Queue) save() error {
	if !q.dirty {
		return nil
	}
	data, err := json.Marshal(q.state)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(q.path+".next", os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, writeErr := f.Write(data)
	err = errors.Join(writeErr, f.Sync(), f.Close())
	if err == nil {
		err = os.Rename(q.path+".next", q.path)
	}
	if err == nil {
		q.dirty = false
	}
	return err
}

func key(e proto.LifecycleObservation) string {
	return e.Session + "\x00" + e.Incarnation + "\x00" + e.Kind + "\x00" + e.Source + "\x00" + e.Ref + strconv.FormatBool(e.Source == "codex" && e.DurationMS > 0)
}

func (q *Queue) remember(k string) {
	if len(q.keys) < capacity*2 {
		q.keys = append(q.keys, k)
	} else {
		delete(q.seen, q.keys[q.nextKey])
		q.keys[q.nextKey] = k
		q.nextKey = (q.nextKey + 1) % len(q.keys)
	}
	q.seen[k] = true
}

// Only inventory hints can yield to input, delivery and terminal boundaries.
// Unknown event kinds retain priority.
func inventoryHint(e proto.LifecycleObservation) bool {
	return e.Source == "inventory" && (e.Kind == proto.LifecycleSessionStarted ||
		e.Kind == proto.LifecycleChildLinked || e.Kind == proto.LifecycleBackgroundStarted)
}

func (q *Queue) add(e proto.LifecycleObservation) {
	k := key(e)
	if q.seen[k] {
		q.pressure.Coalesced++
		return
	}
	events := q.state.Events
	if len(events) >= inventoryLimit && inventoryHint(e) {
		q.pressure.Dropped++
		return
	}
	q.remember(k)
	if len(events) == capacity {
		// Read may have exposed the entire first batch, including before a
		// restart. Only compact unpublished positions past that prefix.
		if i := slices.IndexFunc(events[proto.LifecycleBatchSize:], inventoryHint); i >= 0 {
			i += proto.LifecycleBatchSize
			events = slices.Delete(events, i, i+1)
		} else {
			// A saturated critical queue must still expose its lost range.
			events = slices.Delete(events, 0, 1)
			q.state.First++
		}
		q.pressure.Dropped++
	}
	q.state.Events = append(events, e)
	q.pressure.Peak = max(q.pressure.Peak, len(q.state.Events))
	q.dirty = true
}

// TakePressure reports only congestion, at most once per minute.
func (q *Queue) TakePressure() (Pressure, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	now := q.now()
	if now.Before(q.nextReport) || q.pressure.Peak < inventoryLimit && q.pressure.Dropped == 0 {
		return Pressure{}, false
	}
	p := q.pressure
	p.Depth = len(q.state.Events)
	q.pressure = Pressure{Peak: p.Depth}
	q.nextReport = now.Add(time.Minute)
	return p, true
}

func (q *Queue) Append(events ...proto.LifecycleObservation) error {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, e := range events {
		q.add(e)
	}
	return q.save()
}

// Hook records a Claude process boundary using the hook attempt and the runtime prompt identifier.
func (q *Queue) Hook(session, event, attempt, prompt string, pid int, processStart string) error {
	if !proto.ValidLifecycleSession(session) || attempt == "" {
		return nil
	}
	e := proto.LifecycleObservation{Session: session, At: q.now(), Source: "hook", Ref: proto.LifecycleRef(attempt)}
	if processStart != "" {
		e.Incarnation = proto.LifecycleRef(strconv.Itoa(pid), processStart)
	}
	switch event {
	case "SessionStart":
		e.Kind = proto.LifecycleSessionStarted
		if e.Incarnation != "" {
			e.Ref = e.Incarnation
		}
	case "SessionEnd":
		e.Kind = proto.LifecycleSessionExited
		if e.Incarnation != "" {
			e.Ref = e.Incarnation
		}
	case "UserPromptSubmit":
		e.Kind, e.Turn = proto.LifecycleTurnStarted, e.Ref
		if prompt != "" {
			e.Turn = proto.LifecycleRef(prompt)
		}
		e.Ref = e.Turn
	case "Stop":
		e.Kind = proto.LifecycleTurnFinished
	default:
		return nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.seen[key(e)] {
		return q.save()
	}
	turn := q.state.Open[session]
	switch e.Kind {
	case proto.LifecycleTurnStarted:
		if len(q.state.Open) < capacity || turn.ID != "" {
			q.state.Open[session] = activeTurn{ID: e.Turn, Incarnation: e.Incarnation, At: e.At}
		}
	case proto.LifecycleTurnFinished:
		if turn.ID != "" && turn.Incarnation == e.Incarnation {
			e.Turn = turn.ID
			e.DurationMS = max(0, e.At.Sub(turn.At).Milliseconds())
			delete(q.state.Open, session)
		} else {
			// The Stop is evidence of an end even when its opening hook was missed.
			e.Outcome = "missing_start"
		}
	case proto.LifecycleSessionExited:
		delete(q.state.Open, session)
	}
	q.add(e)
	return q.save()
}

func (q *Queue) Read(req proto.LifecycleBatchRequest) (proto.LifecycleBatch, error) {
	q.mu.Lock()
	defer q.mu.Unlock()
	last := q.state.First + int64(len(q.state.Events)) - 1
	if req.After < 0 || (req.Stream == q.state.Stream && req.After > last) {
		return proto.LifecycleBatch{}, fmt.Errorf("invalid lifecycle acknowledgement")
	}
	if req.Stream == q.state.Stream && req.After >= q.state.First {
		n := int(req.After - q.state.First + 1)
		q.state.Events = slices.Delete(q.state.Events, 0, n)
		q.state.First += int64(n)
		q.dirty = true
	}
	if err := q.save(); err != nil {
		return proto.LifecycleBatch{}, err
	}
	return proto.LifecycleBatch{Stream: q.state.Stream, First: q.state.First,
		Events: slices.Clone(q.state.Events[:min(proto.LifecycleBatchSize, len(q.state.Events))])}, nil
}
