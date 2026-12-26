// Package nativearchive schedules the reversible archive owned by each node.
// The caller serializes queue operations with changes to the corresponding wishes.
package nativearchive

import (
	"errors"
	"hash/crc32"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

const (
	Done        = "done"
	Pending     = "pending"
	Unsupported = "unsupported"
	perMachine  = 4

	// A repeatedly failing tool waits for an ownership change.
	codeFailed = "native_archive_failed"
	failedMost = 8
)

// Owner records the node connection time and the session's ownership.
// Blocked archives wait for a node version, runtime or presence change.
type Owner struct {
	Connected                                  time.Time
	Version, Agent, Source, Instance, Launcher string
	Present                                    bool
}

type Inventory struct {
	Connected time.Time
	Version   string
	Rows      map[string]Owner
}

func (i Inventory) Owner(id string) Owner {
	o := i.Rows[id]
	o.Connected, o.Version = i.Connected, i.Version
	return o
}

func Observe(connected time.Time, version string, rows []proto.Session) Inventory {
	i := Inventory{connected.UTC(), version, make(map[string]Owner, len(rows))}
	for j := range rows {
		s := &rows[j]
		i.Rows[s.SessionID] = Owner{Agent: s.Agent, Source: s.SourceKind, Instance: s.SourceInstanceID, Launcher: s.Launcher, Present: true}
	}
	return i
}

// Record keeps the original setting format. A new wish always replaces the
// previous attempt, including its owner fence.
type Record struct {
	MachineID string    `json:"machine_id"`
	SessionID string    `json:"session_id"`
	Archived  bool      `json:"archived"`
	State     string    `json:"state"`
	Error     string    `json:"error,omitempty"`
	Via       string    `json:"via,omitempty"`
	At        time.Time `json:"at,omitzero"`
	Tries     int       `json:"tries,omitempty"`
	Blocked   *Owner    `json:"blocked,omitempty"`
	Wish      uint64    `json:"-"`
	Legacy    bool      `json:"-"`
}

type Answer struct {
	Native string `json:"native"`
	Via    string `json:"via"`
	Reason string `json:"reason"`
}

func (r Record) Result(now time.Time, owner Owner, method string, answer Answer, err error) Record {
	r.At, r.Blocked, r.Legacy = now.UTC(), nil, false
	r.Error, r.Via = "", ""
	var refusal *rpc.Error
	errors.As(err, &refusal)
	switch {
	case err == nil && answer.Native == Done:
		r.State, r.Tries, r.Via = Done, 0, answer.Via
	case err == nil && answer.Native == Unsupported:
		r.State, r.Tries, r.Error, r.Blocked = Unsupported, 0, answer.Reason, &owner
	case refusal != nil && terminalRefusal(refusal.Code):
		r.State, r.Tries, r.Error = Unsupported, 0, refusal.Error()
	default:
		r.State = Pending
		r.Tries++
		if err != nil {
			r.Error = err.Error()
		}
		if refusal != nil {
			if refusal.Code == codeFailed && r.Tries >= failedMost {
				r.Blocked = &owner
			}
			// Old peers have no method code. Preserve their presentation only.
			r.Legacy = refusal.Code == "" && refusal.Message == "unknown method "+method
		}
	}
	return r
}

func terminalRefusal(code string) bool {
	switch code {
	case "invalid_session_id", proto.CodeNoFolder:
		return true
	}
	return false
}

func (r Record) View() *proto.NativeArchive {
	v := &proto.NativeArchive{Archived: r.Archived, State: r.State, Error: r.Error}
	if r.Legacy {
		v.State, v.Error = Unsupported, ""
	}
	return v
}

func (r Record) Due(now time.Time, owner Owner, first, limit time.Duration) bool {
	if r.Blocked != nil {
		owner.Connected = r.Blocked.Connected
		return *r.Blocked != owner
	}
	if r.State != Pending {
		return false
	}
	delay := first
	for n := 1; n < r.Tries && delay > 0 && delay < limit; n++ {
		delay *= 2
	}
	// Spread retries deterministically even when all wishes hit the cap.
	if first > 0 {
		spread := time.Duration(crc32.ChecksumIEEE([]byte(r.SessionID))%1000) * first / 1000
		delay = min(delay, limit-first) + spread
	}
	return now.Sub(r.At) >= delay
}

type machine struct {
	active  int
	waiting []string
}

// Queue holds only active machines. One worker drains successive keys in
// order, so even a large inventory cannot start a goroutine per session.
type Queue map[string]*machine

func New() Queue { return make(Queue) }

func (q Queue) Admit(machineID, key string) bool {
	m := q[machineID]
	if m == nil {
		m = &machine{}
		q[machineID] = m
	}
	if m.active == perMachine {
		m.waiting = append(m.waiting, key)
		return false
	}
	m.active++
	return true
}

func (q Queue) Next(machineID string) string {
	m := q[machineID]
	if len(m.waiting) > 0 {
		key := m.waiting[0]
		m.waiting[0] = ""
		m.waiting = m.waiting[1:]
		return key
	}
	m.active--
	if m.active == 0 {
		delete(q, machineID)
	}
	return ""
}
