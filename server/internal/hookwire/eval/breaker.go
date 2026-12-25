package eval

import (
	"fmt"
	"maps"
	"slices"
	"sync"
	"time"
)

// A rule that fails breakerFailures times in a row within breakerWindow is paused: it runs no more until it is edited
// or the process starts again, and a stored one stays paused until the owner resumes it.
const (
	breakerFailures = 5
	breakerWindow   = time.Minute
	// breakerMost bounds the rules counted: an edit leaves its old count behind.
	breakerMost = 1024
)

type streak struct {
	id    string
	at    []time.Time // the failures in a row, at most breakerFailures
	why   string      // once tripped
	since time.Time
	kept  bool // the store keeps the rule paused, so its resume starts it over
}

type breaker struct {
	mu    sync.Mutex
	rules map[string]*streak
}

// Trip is a rule the breaker paused in this process.
type Trip struct {
	RuleID, Why string
	Since       time.Time
}

func (b *breaker) why(key string) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	if s := b.rules[key]; s != nil {
		return s.why
	}
	return ""
}

func (b *breaker) succeeded(key string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if s := b.rules[key]; s != nil && s.why == "" {
		delete(b.rules, key)
	}
}

// failed counts a failure and returns why, only when this one trips the rule.
func (b *breaker) failed(key, id string, now time.Time, err error) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	s := b.rules[key]
	if s == nil {
		if b.rules == nil {
			b.rules = map[string]*streak{}
		}
		if len(b.rules) >= breakerMost {
			maps.DeleteFunc(b.rules, func(_ string, s *streak) bool { return s.why == "" }) // a trip is never forgotten
		}
		s = &streak{id: id}
		b.rules[key] = s
	}
	if s.why != "" {
		return ""
	}
	s.at = append(s.at, now)
	if len(s.at) > breakerFailures {
		s.at = slices.Delete(s.at, 0, 1)
	}
	if len(s.at) < breakerFailures || now.Sub(s.at[0]) > breakerWindow {
		return ""
	}
	text := err.Error()
	s.why = fmt.Sprintf("it failed %d times in a row within %ds, last: %s", breakerFailures,
		int(breakerWindow.Seconds()), clip(text, 200))
	s.since = now
	return s.why
}

// keep marks a tripped rule as one the store keeps paused.
func (b *breaker) keep(key string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if s := b.rules[key]; s != nil && s.why != "" {
		s.kept = true
	}
}

// stored takes what the store says of a rule: a pause it kept and has lifted starts the rule over.
func (b *breaker) stored(key string, paused bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	switch s := b.rules[key]; {
	case s == nil:
	case paused:
		s.kept = true
	case s.kept:
		delete(b.rules, key)
	}
}

func (b *breaker) trips() []Trip {
	b.mu.Lock()
	defer b.mu.Unlock()
	var out []Trip
	for _, s := range b.rules {
		if s.why != "" {
			out = append(out, Trip{s.id, s.why, s.since})
		}
	}
	slices.SortFunc(out, func(x, y Trip) int { return x.Since.Compare(y.Since) })
	return out
}
