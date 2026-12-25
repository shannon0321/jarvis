package peer

import (
	"context"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/identity"
)

const (
	// ccPluginStale is how long after its last poll a plugin still counts: an idle one polls again at once, a busy
	// session's plugin keeps polling too (the node, not the plugin, tells whether the session rests).
	ccPluginStale = 90 * time.Second
	// ccPluginQueuedTTL bounds how long queued session settings wait for the session's plugin to poll again.
	ccPluginQueuedTTL = 2 * time.Minute
)

// PluginMessage is one message handed to a plugin, as the poll answers it.
type PluginMessage struct {
	ID         string `json:"id"`
	Text       string `json:"text"`
	DeadlineMS int64  `json:"deadline_ms"`
}

// PluginInterrupt asks the plugin to abort the running main-loop turn via $.turn.abort.
type PluginInterrupt struct {
	ID         string `json:"id"`
	DeadlineMS int64  `json:"deadline_ms"`
}

// PluginSettings is a session-only model / effort override handed to a plugin on /poll.
type PluginSettings struct {
	ID     string `json:"id"`
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
}

type queuedSettings struct {
	settings PluginSettings
	at       time.Time
}

// PluginDelivery is what a woken poll returns to the plugin.
type PluginDelivery struct {
	Messages  []PluginMessage  `json:"messages"`
	Interrupt *PluginInterrupt `json:"interrupt,omitempty"`
	Settings  *PluginSettings  `json:"settings,omitempty"`
}

// PluginAck is what the plugin said became of a message, Interrupt or Settings update.
type PluginAck struct {
	Submitted bool
	Reason    string
}

type PluginCaps struct {
	BusyInput bool
	Interrupt bool
	Settings  bool
}

// pluginSession is a session whose plugin polls this node.
type pluginSession struct {
	pid             int
	version, engine string
	caps            PluginCaps
	seen            time.Time
	// poll is the waiting poll's hand-off, nil while none waits; done ends it early (a newer poll).
	poll chan PluginDelivery
	done chan struct{}
	acks map[string]chan PluginAck // messages, interrupts or Settings handed over and not settled, by id
}

// PluginRegistry is every session whose plugin Polled this node since it started; its zero value is ready.
type PluginRegistry struct {
	mu       sync.Mutex
	sessions map[string]*pluginSession
	queued   map[string]queuedSettings
}

// Polled records a poll from session id's claude pid and makes it the session's waiting poll; the poll it replaces
// (the same session's, still waiting) is ended. When Settings were pre-queued for id and the plugin supports Settings,
// Polled returns them immediately without leaving a waiting channel. It also returns whether capabilities changed.
func (r *PluginRegistry) Polled(id string, pid int, version, engine string, caps PluginCaps) (poll chan PluginDelivery, done chan struct{}, immediate *PluginSettings, capabilitiesChanged bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.sessions == nil {
		r.sessions = map[string]*pluginSession{}
	}
	now := time.Now()
	for other, o := range r.sessions {
		if o.poll == nil && len(o.acks) == 0 && now.Sub(o.seen) > ccPluginStale {
			delete(r.sessions, other) // its claude exited or moved on; a live one polls again and is back
		}
	}
	for qid, q := range r.queued {
		if now.Sub(q.at) > ccPluginQueuedTTL {
			delete(r.queued, qid)
		}
	}
	s := r.sessions[id]
	isNew := false
	if s == nil || s.pid != pid {
		s = &pluginSession{pid: pid, acks: map[string]chan PluginAck{}}
		r.sessions[id] = s
		isNew = true
	}
	if s.done != nil {
		close(s.done)
		s.poll, s.done = nil, nil
	}
	changed := isNew || s.caps != caps
	s.version, s.engine, s.caps, s.seen = version, engine, caps, now
	if caps.Settings {
		if q, ok := r.queued[id]; ok {
			delete(r.queued, id)
			cp := q.settings
			return nil, nil, &cp, changed
		}
	}
	s.poll, s.done = make(chan PluginDelivery, 1), make(chan struct{})
	return s.poll, s.done, nil, changed
}

// PollEnded takes poll off session id when it is still the waiting one; ok false when a delivery was handed to it (or
// a newer poll replaced it), which the caller then reads from it.
func (r *PluginRegistry) PollEnded(id string, poll chan PluginDelivery) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.sessions[id]
	if s == nil || s.poll != poll {
		return false
	}
	s.poll, s.done = nil, nil
	s.seen = time.Now()
	return true
}

// Present reports whether this native process has a current plugin poll.
func (r *PluginRegistry) Present(id string, pid int) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.sessions[id]
	return s != nil && s.pid == pid && (s.poll != nil || time.Since(s.seen) < ccPluginStale)
}

// BusyInputCapable reports whether session id's polling plugin supports queueing owner messages while a turn runs.
func (r *PluginRegistry) BusyInputCapable(id string, pid int) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.sessions[id]
	return s != nil && s.pid == pid && s.caps.BusyInput && (s.poll != nil || time.Since(s.seen) < ccPluginStale)
}

// InterruptCapable reports whether session id's polling plugin supports aborting the active turn via $.turn.abort.
func (r *PluginRegistry) InterruptCapable(id string, pid int) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.sessions[id]
	return s != nil && s.pid == pid && s.caps.Interrupt && (s.poll != nil || time.Since(s.seen) < ccPluginStale)
}

// SettingsCapable reports whether session id's polling plugin supports session-scoped model/effort updates.
func (r *PluginRegistry) SettingsCapable(id string, pid int) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.sessions[id]
	return s != nil && s.pid == pid && s.caps.Settings && (s.poll != nil || time.Since(s.seen) < ccPluginStale)
}

// QueueSettings stores desired model/effort Settings for session id so the next Settings-capable poll receives them
// immediately (or wakes a currently waiting poll right away).
func (r *PluginRegistry) QueueSettings(id, model, effort string) {
	if id == "" || (model == "" && effort == "") {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.queued == nil {
		r.queued = map[string]queuedSettings{}
	}
	prev := r.queued[id].settings
	if model == "" {
		model = prev.Model
	}
	if effort == "" {
		effort = prev.Effort
	}
	upd := PluginSettings{
		ID:     strings.ReplaceAll(identity.NewUUID(), "-", ""),
		Model:  model,
		Effort: effort,
	}
	if s := r.sessions[id]; s != nil && s.caps.Settings && s.poll != nil {
		s.poll <- PluginDelivery{Messages: []PluginMessage{}, Settings: &upd}
		s.poll, s.done = nil, nil
		delete(r.queued, id)
		return
	}
	r.queued[id] = queuedSettings{settings: upd, at: time.Now()}
}

// Expect makes room for the plugin's word on item mid, before it is handed over.
func (r *PluginRegistry) Expect(id, mid string) chan PluginAck {
	r.mu.Lock()
	defer r.mu.Unlock()
	ch := make(chan PluginAck, 1)
	if s := r.sessions[id]; s != nil {
		s.acks[mid] = ch
	}
	return ch
}

// Settle forgets item mid.
func (r *PluginRegistry) Settle(id, mid string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if s := r.sessions[id]; s != nil {
		delete(s.acks, mid)
	}
}

// Acked passes the plugin's word on item mid on, false for an item the node is not waiting on.
func (r *PluginRegistry) Acked(id string, pid int, mid string, a PluginAck) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.sessions[id]
	if s == nil || s.pid != pid {
		return false
	}
	ch, ok := s.acks[mid]
	if !ok {
		return false
	}
	select {
	case ch <- a:
	default:
	}
	return true
}

// HandOver gives d to session id's waiting poll from claude pid, waiting up to wait for one; false when none took it.
func (r *PluginRegistry) HandOver(ctx context.Context, id string, pid int, d PluginDelivery, wait time.Duration) bool {
	if d.Messages == nil {
		d.Messages = []PluginMessage{}
	}
	deadline := time.Now().Add(wait)
	for {
		r.mu.Lock()
		s := r.sessions[id]
		if s != nil && s.pid == pid && s.poll != nil {
			s.poll <- d // room for one, and only handed over once: the poll is taken off below
			s.poll, s.done = nil, nil
			r.mu.Unlock()
			return true
		}
		r.mu.Unlock()
		if time.Now().After(deadline) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// PluginStatus is one session in claude-plugin.Status.
type PluginStatus struct {
	SessionID     string    `json:"session_id"`
	PID           int       `json:"pid"`
	PluginVersion string    `json:"plugin_version"`
	EngineVersion string    `json:"engine_version"`
	Polling       bool      `json:"polling"`
	SeenAt        time.Time `json:"seen_at"`
}

// Status lists the sessions whose plugin Polled, those whose claude still runs (live: by session, its pid).
// A nil inventory takes a snapshot without expiring observations.
func (r *PluginRegistry) Status(live map[string]int) []PluginStatus {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := []PluginStatus{}
	for id, s := range r.sessions {
		if live != nil && live[id] != s.pid {
			delete(r.sessions, id) // its claude exited, or went on in another session (a /clear polls under the new id)
			continue
		}
		out = append(out, PluginStatus{SessionID: id, PID: s.pid, PluginVersion: s.version, EngineVersion: s.engine,
			Polling: s.poll != nil, SeenAt: s.seen.UTC()})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].SessionID < out[j].SessionID })
	return out
}
