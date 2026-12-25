package todorecord

import (
	"encoding/json"
	"slices"
	"time"
)

// Assignment is what one member answers for on its to-do: a title for its part, the texts of the to-do's criteria it
// is to show met, its own estimate, whether it reported its part done, and how many times it was sent back. The
// to-do keeps one ledger and one acceptance; the assignment only divides the work.
type Assignment struct {
	Title         string   `json:"title"`
	Criteria      []string `json:"criteria,omitempty"`
	ExpectMinutes int      `json:"expect_minutes,omitempty"`
	State         string   `json:"state,omitempty"`
	Round         int      `json:"round,omitempty"`
	// Extended counts the times the hub moved ExpectMinutes later on its own because the member made progress.
	Extended int `json:"extended,omitempty"`
	// Since is when the member's estimate clock last started: at its link, on a rework and when the to-do returned to
	// progress. Zero (a part written before this field): the link time.
	Since time.Time `json:"since,omitzero"`
	// DueToldAt is when the supervisor was told this part's estimate fell due; set again only when the estimate moves
	// or the clock restarts.
	DueToldAt time.Time `json:"due_told_at,omitzero"`
}

// Decode reads a stored assignment; nil for none and for what cannot be read (the row then works on the whole to-do).
func DecodeAssignment(raw []byte) *Assignment {
	if len(raw) == 0 {
		return nil
	}
	var a Assignment
	if json.Unmarshal(raw, &a) != nil {
		return nil
	}
	return &a
}

// Encode is the stored form of a; nil for nil.
func (a *Assignment) Encode() json.RawMessage {
	if a == nil {
		return nil
	}
	raw, _ := json.Marshal(a)
	return raw
}

// Clone is a copy that shares nothing with a.
func (a *Assignment) Clone() *Assignment {
	if a == nil {
		return nil
	}
	c := *a
	c.Criteria = slices.Clone(a.Criteria)
	return &c
}

// Numbers are the numbers (from 1) of a's criteria among the to-do's, in the to-do's order; a criterion the to-do no
// longer has is left out.
func (a Assignment) Numbers(todoCriteria []string) []int {
	var out []int
	for i, c := range todoCriteria {
		if slices.Contains(a.Criteria, c) {
			out = append(out, i+1)
		}
	}
	return out
}

// Restarted is a copy of a with its clock started at at: the estimate is not told yet.
func (a *Assignment) Restarted(at time.Time) *Assignment {
	c := a.Clone()
	c.Since, c.DueToldAt = at, time.Time{}
	return c
}
