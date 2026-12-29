package digestfmt

import (
	"crypto/sha256"
	"encoding/json"
	"slices"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

type observation struct {
	seq    uint64
	spec   int
	hashes [][32]byte
}

// checkStreak is the run of check_due notices a reader acknowledged for one task with nothing else between them: the
// note they carried and how many there were.
type checkStreak struct {
	seq   uint64
	note  [32]byte
	count int
}

// Rules apply to the recipient. Evidence diffs apply only to a particular task.
type reader struct {
	kinds  map[string]bool
	tasks  map[string]observation
	checks map[string]checkStreak
}

// Delivery belongs to exactly one rendered message. Queue admission and failed sends discard it.
type Delivery struct {
	session string
	reader  *reader
	kinds   map[string]bool
	tasks   map[string]observation
	checks  map[string]checkStreak
	ended   map[string]bool // tasks with another signal, which ends their check_due streak
}

func Facts(rev int, criteria []managerstore.TodoCriterion, ledger []assistantwire.CriterionEvidenceView) *prompts.ReviewFacts {
	if len(criteria) == 0 {
		return nil
	}
	facts := &prompts.ReviewFacts{Revision: rev}
	for i, c := range criteria {
		line := prompts.ReviewFact{Number: i + 1, Text: c.Criterion, State: c.State, Source: c.By, Evidence: textfmt.OneLine(c.Evidence), Missing: true}
		for _, v := range ledger {
			if v.CriterionID != c.Criterion {
				continue
			}
			line.Fingerprint, line.Verifier, line.Result = v.SubjectFingerprint, v.VerifierID, v.Result
			line.Expired, line.Policy, line.Missing = v.Expired, v.Policy, !v.Reusable || c.State == "not_met"
			line.VerifiedAt, line.TTL = v.VerifiedAt.Unix(), v.TTL
			break
		}
		data, _ := json.Marshal([]any{c, line})
		line.Hash = sha256.Sum256(data)
		facts.Lines = append(facts.Lines, line)
	}
	return facts
}

// Prepare computes differences against acknowledged reads only. The same batch
// can contain multiple workers and multiple signal kinds for one task.
func (m *RuleMemory) Prepare(session string, entries []prompts.SuperviseEntry) *Delivery {
	if session == "" {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.readers[session]
	if r == nil {
		if m.readers == nil || len(m.readers) >= maxTrackedRuleSessions {
			m.readers = map[string]*reader{}
		}
		r = &reader{kinds: map[string]bool{}, tasks: map[string]observation{}, checks: map[string]checkStreak{}}
		m.readers[session] = r
	}
	m.next++
	d := &Delivery{session: session, reader: r, kinds: map[string]bool{}, tasks: map[string]observation{}, checks: map[string]checkStreak{}, ended: map[string]bool{}}
	for _, e := range entries {
		if e.Kind != "check_due" {
			d.ended[e.ID] = true
		}
	}
	for i := range entries {
		e := &entries[i]
		if !e.OmitRule {
			d.kinds[e.Kind] = true
		}
		prev := r.tasks[e.ID]
		changed := e.SpecChange != nil || e.Facts != nil && prev.seq > 0 && prev.spec != e.Facts.Revision
		// Each waiting worker needs a decision, even if another worker
		// already received the same kind of wake in this session.
		decision := e.Kind == "worker_input" || e.Kind == "worker_stopped" && e.Session != "" && e.Last != ""
		e.OmitRule = e.OmitRule || r.kinds[e.Kind] && !changed && !decision
		if e.Facts == nil {
			continue
		}
		f := *e.Facts
		obs := observation{seq: m.next, spec: f.Revision}
		f.Lines = slices.Clone(f.Lines)
		for n, line := range f.Lines {
			obs.hashes = append(obs.hashes, line.Hash)
			f.Lines[n].Unchanged = !changed && n < len(prev.hashes) && prev.hashes[n] == line.Hash
		}
		e.Facts = &f
		d.tasks[e.ID] = obs
	}
	for i := range entries {
		if e := &entries[i]; e.Kind == "check_due" && !d.ended[e.ID] {
			d.streak(e, m.next)
		}
	}
	return d
}

// streak marks e, a check_due notice, as a repeat (Repeats) when the reader's last acknowledged notices for its task
// were check_due notices with the same note and its recorded facts have not changed since: the main conversation then
// reads one line instead of the same note and facts again. It runs after the facts are compared.
func (d *Delivery) streak(e *prompts.SuperviseEntry, seq uint64) {
	next := checkStreak{seq: seq, note: sha256.Sum256([]byte(e.Detail)), count: 1}
	prev, ok := d.reader.checks[e.ID]
	unchanged := e.SpecChange == nil && (e.Facts == nil || !slices.ContainsFunc(e.Facts.Lines, func(l prompts.ReviewFact) bool { return !l.Unchanged }))
	if ok && prev.note == next.note && unchanged {
		e.Repeats, next.count = prev.count, prev.count+1
	}
	d.checks[e.ID] = next
}

// Confirm rejects callbacks that raced a reset or a newer delivery.
func (m *RuleMemory) Confirm(d *Delivery) {
	if d == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.readers[d.session] != d.reader {
		return
	}
	for kind := range d.kinds {
		d.reader.kinds[kind] = true
	}
	for id := range d.ended {
		delete(d.reader.checks, id)
	}
	for id, c := range d.checks {
		if prev, ok := d.reader.checks[id]; ok && c.seq <= prev.seq {
			continue
		}
		if len(d.reader.checks) >= 1024 {
			clear(d.reader.checks)
		}
		d.reader.checks[id] = c
	}
	for id, obs := range d.tasks {
		prev := d.reader.tasks[id]
		if obs.seq <= prev.seq || obs.spec < prev.spec {
			continue
		}
		if len(d.reader.tasks) >= 1024 {
			clear(d.reader.tasks)
		}
		d.reader.tasks[id] = obs
	}
}

func Readings(criteria []managerstore.TodoCriterion) []prompts.SuperviseCriterion {
	var out []prompts.SuperviseCriterion
	for _, c := range criteria {
		out = append(out, prompts.SuperviseCriterion{Text: c.Criterion, State: c.State, Evidence: c.Evidence, By: c.By})
	}
	return out
}

// DecodeSignals distinguishes an empty structured list from a legacy text-only relay.
func DecodeSignals[T any](raw string) ([]T, bool) {
	var list []T
	if raw == "" || json.Unmarshal([]byte(raw), &list) != nil {
		return nil, false
	}
	return list, true
}
