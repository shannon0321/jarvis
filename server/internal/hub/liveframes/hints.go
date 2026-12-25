package liveframes

import (
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"slices"
	"strconv"
	"time"
)

type listHint struct {
	Changed  [][2]string `json:"changed,omitempty"`
	Revision string      `json:"revision"`
	Since    string      `json:"since,omitempty"`
	Type     string      `json:"type"`
}

// ListHints belongs to one socket writer. Only unsequenced index hints
// can be delayed. The first is immediate and subsequent hints share one
// fixed deadline, even under a continuous stream of updates.
type ListHints struct {
	Due     <-chan time.Time
	next    time.Time
	pending listHint
}

func (h *ListHints) Hold(frame []byte) bool {
	// Coalescing discards the original envelope. Forward sequenced or
	// extended frames intact, including hints from newer producers.
	var hint listHint
	if jsonv2.Unmarshal(frame, &hint, jsonv2.RejectUnknownMembers(true)) != nil || hint.Type != "sessions_list" || hint.Revision == "" {
		return false
	}
	now := time.Now()
	if h.Due == nil {
		if !now.Before(h.next) {
			h.next = now.Add(time.Second)
			return false
		}
		h.pending = hint
		h.Due = time.After(h.next.Sub(now))
		return true
	}
	p := &h.pending
	// A gap, an older peer, or a large union needs an ordinary invalidation.
	if p.Since == "" || p.Revision != hint.Since || hint.Changed == nil {
		p.Since, p.Changed = "", nil
	} else {
		for _, id := range hint.Changed {
			if !slices.Contains(p.Changed, id) {
				p.Changed = append(p.Changed, id)
			}
			if len(p.Changed) > MaxChanged {
				p.Since, p.Changed = "", nil
				break
			}
		}
	}
	p.Revision = hint.Revision
	return true
}

func (h *ListHints) Flush() []byte {
	out, _ := json.Marshal(h.pending)
	h.pending = listHint{}
	h.Due = nil
	h.next = time.Now().Add(time.Second)
	return out
}

const MaxChanged = 64

// DetailedHint encodes the index journal's JSON identity tuples. Revision
// tokens are opaque ASCII cursor strings issued by the session index.
func DetailedHint(before, revision string, ids []string) []byte {
	detailed := []byte(`{"changed":[`)
	for i, id := range ids {
		if !json.Valid([]byte(id)) {
			return nil
		}
		if i > 0 {
			detailed = append(detailed, ',')
		}
		detailed = append(detailed, id...)
	}
	detailed = strconv.AppendQuote(append(detailed, `],"revision":`...), revision)
	detailed = strconv.AppendQuote(append(detailed, `,"since":`...), before)
	return append(detailed, `,"type":"sessions_list"}`...)
}
