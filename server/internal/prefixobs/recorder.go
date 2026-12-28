// Package prefixobs compares local inputs to the prompt cache. It never retains
// source text or writes identifiers, digests or user-controlled labels to logs.
package prefixobs

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"strconv"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

type digest [sha256.Size]byte
type sample struct {
	first, second, event digest
	at                   time.Time
}

// Recorder holds process-local baselines. Eviction makes a sample initial again.
type Recorder struct {
	key   [32]byte
	now   func() time.Time
	logf  func(string, ...any)
	mu    sync.Mutex
	last  map[digest]sample
	order []digest
	next  int
}

const capacity = 1024

// New starts an independent observation scope with a fresh, memory-only key.
func New(now func() time.Time, logf func(string, ...any)) *Recorder {
	r := &Recorder{now: now, logf: logf, last: make(map[digest]sample)}
	rand.Read(r.key[:])
	return r
}

func (r *Recorder) sum(parts ...string) digest {
	h := hmac.New(sha256.New, r.key[:])
	var size [8]byte
	for _, s := range parts {
		binary.BigEndian.PutUint64(size[:], uint64(len(s)))
		h.Write(size[:])
		h.Write([]byte(s))
	}
	var result digest
	h.Sum(result[:0])
	return result
}

type delta struct {
	initial, first, second, repeat bool
	gap                            string
}

func (r *Recorder) change(kind, id string, cur sample) delta {
	k := r.sum(kind, id)
	r.mu.Lock()
	defer r.mu.Unlock()
	prev, ok := r.last[k]
	if ok && cur.first == prev.first && cur.second == prev.second && cur.event == prev.event {
		return delta{repeat: true}
	}
	if !ok {
		if len(r.order) < capacity {
			r.order = append(r.order, k)
		} else {
			delete(r.last, r.order[r.next])
			r.order[r.next] = k
			r.next = (r.next + 1) % capacity
		}
	}
	cur.at = r.now()
	r.last[k] = cur
	d := delta{initial: !ok, first: ok && cur.first != prev.first, second: ok && cur.second != prev.second, gap: "unknown"}
	if ok {
		switch elapsed := cur.at.Sub(prev.at); {
		case elapsed < time.Minute:
			d.gap = "lt_1m"
		case elapsed < 5*time.Minute:
			d.gap = "1m_5m"
		case elapsed < time.Hour:
			d.gap = "5m_1h"
		default:
			d.gap = "ge_1h"
		}
	}
	return d
}

// Catalog compares discovery separately from the ordered declarations on a successful tools/list.
func (r *Recorder) Catalog(discovery string, visible []byte) {
	d := r.change("catalog", "", sample{first: r.sum(discovery), second: r.sum(string(visible))})
	if !d.repeat {
		r.logf("prefix catalog initial=%t discovery_changed=%t projection_changed=%t declaration_bytes=%d gap=%s", d.initial, d.first, d.second, len(visible), d.gap)
	}
}

// Rules tracks the prepared version, including optional skills and space revisions.
func (r *Recorder) Rules(scope, md, guide, skills, space string) {
	d := r.change("rules", scope, sample{first: r.sum(md, guide, skills, space)})
	if !d.repeat {
		r.logf("prefix rules initial=%t rules_changed=%t rule_bytes=%d guide_bytes=%d gap=%s", d.initial, d.first, len(md), len(guide), d.gap)
	}
}

// Tools records native startup names in order. The MCP projection includes full definitions.
func (r *Recorder) Tools(id string, names []string) {
	d := r.change("startup", id, sample{first: r.sum(names...)})
	if !d.repeat {
		b, _ := json.Marshal(names)
		r.logf("prefix startup initial=%t tools_changed=%t name_bytes=%d gap=%s", d.initial, d.first, len(b), d.gap)
	}
}

func count(n *int64) string {
	if n == nil || *n < 0 {
		return "unknown"
	}
	return strconv.FormatInt(*n, 10)
}

// Session samples the shared harness projection and logs a change of its model or history. The first sample of a session
// is no change: a node samples all it has again after each reload. Each logged count describes the snapshot.
func (r *Recorder) Session(s *proto.Session) {
	if (!s.Assistant && !s.StartedByPersona) || s.Archived || s.Facets == nil {
		return
	}
	t := s.Facets.ContextTelemetry
	if t == nil {
		t = &proto.ContextTelemetry{}
		if m := s.Facets.Context; m != nil && m.Source == proto.ContextSourceReported {
			t.InputTokens, t.CachedInputTokens, t.OutputTokens = m.InputTokens, m.CacheReadTokens, m.OutputTokens
		}
	}
	var turn string
	if v := s.Facets.Turn; v != nil {
		turn = v.ID
	}
	model := r.sum(s.Agent, s.Launcher, s.Model, s.Effort, s.PermissionMode)
	history := r.sum(s.SourceThreadID, strconv.FormatInt(s.StartedAt().UnixNano(), 10))
	input, cached := count(t.InputTokens), count(t.CachedInputTokens)
	d := r.change("snapshot", s.SessionID, sample{first: model, second: history, event: r.sum(turn, input, cached, count(t.OutputTokens))})
	if d.first || d.second {
		r.logf("prefix snapshot model_changed=%t history_changed=%t gap=%s input_tokens=%s cache_read_tokens=%s", d.first, d.second, d.gap, input, cached)
	}
}

// Recovery compares actual checkpoint generations independently of repeated delivery.
func (r *Recorder) Recovery(id, checkpoint string, bytes int) {
	d := r.change("recovery", id, sample{first: r.sum(checkpoint)})
	if !d.repeat {
		r.logf("prefix recovery initial=%t history_changed=%t recovery_bytes=%d gap=%s", d.initial, d.first, bytes, d.gap)
	}
}

// Request observes a native usage event where the adapter provides one.
// Repeated streaming updates for the same request and counters are coalesced.
func (r *Recorder) Request(id, model, request string, usage proto.ContextTelemetry) {
	input, cached := count(usage.InputTokens), count(usage.CachedInputTokens)
	d := r.change("request", id, sample{first: r.sum(model), event: r.sum(request, input, cached, count(usage.CacheWriteTokens))})
	if !d.repeat {
		r.logf("prefix request initial=%t model_changed=%t gap=%s input_tokens=%s cache_read_tokens=%s cache_write_tokens=%s", d.initial, d.first, d.gap, input, cached, count(usage.CacheWriteTokens))
	}
}

// Total sums reported counters without inventing values for absent fields.
func Total(values ...*int64) int64 {
	var n int64
	for _, v := range values {
		if v != nil {
			n += *v
		}
	}
	return n
}
