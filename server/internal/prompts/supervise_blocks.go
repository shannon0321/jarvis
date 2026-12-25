package prompts

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The supervision message of both audiences is one block per to-do: its signals merged into one line, its criteria
// numbered one per line with their state and evidence, and what its Agent said last (assistant/supervise_block). The
// blocks are built here from the entries.

// The audiences of a supervision message.
const (
	SuperviseForMain   = "main"   // a conversation (assistant/supervise)
	SuperviseForLeader = "leader" // a to-do's supervisor Agent (agents/worker_supervise)
)

// SuperviseCriterion is one done_when entry of a to-do with the latest report or check of it: State is pending, met or
// not_met; By says who recorded it (agent:<machine>/<session>, supervisor:<conversation>, judge, hub).
type SuperviseCriterion struct{ Text, State, Evidence, By string }

// SuperviseSignal is one signal of a block: what happened (What) and what comes with it (Detail, one line per fact).
type SuperviseSignal struct {
	OmitRule           bool
	Kind, What, Detail string
	Channel            *SuperviseChannelFault
}

// SuperviseCriterionLine is one criterion of a block, numbered from 1 in the to-do's order.
type SuperviseCriterionLine struct {
	N                         int
	Text, State, Evidence, By string
}

// SuperviseWords is what one Agent of a to-do said last: Session is its session id, Whole that Text is all of it, Link
// the page that opens at it.
type SuperviseWords struct {
	Session, Text, Link string
	Whole               bool
}

// ReviewFacts separates reported states from independent observations.
type ReviewFacts struct {
	Revision int
	Lines    []ReviewFact
}

func (f ReviewFacts) HasMissing() bool {
	return slices.ContainsFunc(f.Lines, func(line ReviewFact) bool { return line.Missing })
}

// ReviewFact is one criterion as recorded: its words, its state, who recorded it and on what evidence.
type ReviewFact struct {
	Number                                               int
	Text, Evidence                                       string
	State, Source, Fingerprint, Verifier, Result, Policy string
	VerifiedAt, TTL                                      int64
	Missing, Expired, Unchanged                          bool
	Hash                                                 [32]byte `json:"-"`
}

// SuperviseBlock is one to-do in a supervision message.
type SuperviseBlock struct {
	Facts           *ReviewFacts
	N               int
	Role            string
	ID, Title, Link string
	SpecChange      *SpecChange
	Own             bool // the supervisor Agent's own to-do, not a worker's
	Kinds           []string
	Multi           bool
	Signals         []SuperviseSignal
	Criteria        []SuperviseCriterionLine
	NoCriteria      bool             // none were recorded
	ShowCriteria    bool             // at least one line (or the lack of any) is told
	Words           []SuperviseWords // the last words of each Agent (session) with an entry in the block
	LinksReply      bool             // a last reply comes with its link
	Gone            string           // when set, the whole block is this one line
}

// SuperviseBlocks groups the entries in order into one block per to-do for the given role.
func SuperviseBlocks(entries []SuperviseEntry, role string) []SuperviseBlock {
	var out []SuperviseBlock
	at := map[string]int{}
	specFromTodo := map[int]bool{}
	blockTexts := map[int][]string{}
	entries = slices.Clone(entries)
	boundReplies(entries)
	for i := range entries { // against the replies as told: what is left out of one must not be the reason to leave out more
		entries[i] = DedupeSuperviseWords(entries[i])
	}
	for _, e := range entries {
		if role != SuperviseForMain {
			e.LastLink = "" // a supervisor Agent does not write to the owner
		}
		i, seen := at[e.ID]
		if !seen || e.ID == "" {
			i = len(out)
			at[e.ID] = i
			out = append(out, SuperviseBlock{N: i + 1, Role: role, ID: e.ID, Title: e.Title, Link: e.Link, Own: e.Own,
				Criteria: criterionLines(e), NoCriteria: len(e.Criteria)+len(e.DoneWhen) == 0})
			out[i].ShowCriteria = !e.SpecFromTodo && e.Kind != "accepted" && len(e.Standings) == 0
		}
		b := &out[i]
		if e.Facts != nil && (role != SuperviseForMain || e.Repeats == 0) {
			b.Facts = e.Facts
		}
		if e.Kind == "ready_for_main_closeout" {
			b.Criteria, b.NoCriteria, b.ShowCriteria = criterionLines(e), len(e.Criteria) == 0, true
		} else if e.SpecFromTodo && !slices.Contains(b.Kinds, "ready_for_main_closeout") {
			specFromTodo[i] = true
			b.ShowCriteria = false
		} else if !specFromTodo[i] && e.Kind != "accepted" && len(e.Standings) == 0 {
			b.ShowCriteria = true
		}
		if b.SpecChange == nil {
			b.SpecChange = e.SpecChange
		}
		what, detail := "assistant/supervise_what", "assistant/supervise_detail"
		if role == SuperviseForLeader {
			what, detail = "agents/worker_supervise_what", "agents/worker_supervise_detail"
		}
		b.Signals = append(b.Signals, SuperviseSignal{Kind: e.Kind, OmitRule: e.OmitRule, Channel: e.Channel,
			What:   strings.TrimSpace(render(what, e)),
			Detail: strings.TrimSpace(render(detail, struct{ E SuperviseEntry }{e}))})
		if !slices.Contains(b.Kinds, e.Kind) {
			b.Kinds = append(b.Kinds, e.Kind)
		}
		for _, words := range append([]string{e.Said}, e.Evidence...) {
			if n := normWords(words); n != "" {
				blockTexts[i] = append(blockTexts[i], n)
			}
		}
		if e.Last != "" && !slices.ContainsFunc(b.Words, func(w SuperviseWords) bool { return w.Session == e.Session }) {
			nLast := normWords(e.Last)
			if !slices.ContainsFunc(blockTexts[i], func(prior string) bool { return containsSegment(prior, nLast) }) {
				b.Words = append(b.Words, SuperviseWords{Session: e.Session, Text: e.Last, Whole: e.LastWhole, Link: e.LastLink})
			}
		}
		b.LinksReply = b.LinksReply || e.LastLink != ""
		b.Multi = len(b.Signals) > 1
		b.Link = cmpOr(b.Link, e.Link)
	}
	return out
}

// DedupeSuperviseWords tells each thing once: a report or a last reply goes when the other has all of it, and a piece of
// evidence when the words or a criterion of the same message say it. Words go whole or stay whole: a line taken out of
// them can change what the rest says.
func DedupeSuperviseWords(e SuperviseEntry) SuperviseEntry {
	e.Said = strings.TrimSpace(e.Said)
	e.Last = strings.TrimSpace(e.Last)

	if said, last := normWords(e.Said), normWords(e.Last); containsSegment(said, last) {
		e.Last = ""
	} else if containsSegment(last, said) {
		e.Said = ""
	}

	if len(e.Evidence) > 0 {
		raw := make([]string, 0, len(e.Evidence))
		norms := make([]string, 0, len(e.Evidence))
		for _, item := range e.Evidence {
			item = strings.TrimSpace(item)
			n := normWords(item)
			if n == "" {
				continue
			}
			raw = append(raw, item)
			norms = append(norms, n)
		}
		var unique []string
		for i, item := range raw {
			n := norms[i]
			redundant := false
			for j, other := range norms {
				if j == i {
					continue
				}
				if other == n && j < i || len(other) > len(n) && containsSegment(other, n) {
					redundant = true
					break
				}
			}
			if !redundant {
				unique = append(unique, item)
			}
		}
		nSaid, nLast := normWords(e.Said), normWords(e.Last)
		var kept []string
		for _, item := range unique {
			nEv := normWords(item)
			if nSaid != "" && containsSegment(nSaid, nEv) || e.Facts != nil && slices.ContainsFunc(e.Facts.Lines, func(l ReviewFact) bool {
				return !l.Unchanged && containsSegment(normWords(l.Evidence), nEv)
			}) {
				continue
			}
			if nLast != "" && containsSegment(nLast, nEv) {
				continue
			}
			if nSaid != "" && len(nEv) > len(nSaid) && containsSegment(nEv, nSaid) {
				e.Said, nSaid = "", ""
			}
			kept = append(kept, item)
		}
		e.Evidence = kept
	}
	return e
}

func normWords(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

// containsSegment reports whether needle equals haystack or appears in haystack
// on non-mid-word UTF-8 rune boundaries (preventing false mid-word matches across
// ASCII and Unicode letters or digits).
func containsSegment(haystack, needle string) bool {
	if needle == "" || haystack == "" || len(needle) > len(haystack) {
		return false
	}
	if haystack == needle {
		return true
	}
	firstNeedle, _ := utf8.DecodeRuneInString(needle)
	lastNeedle, _ := utf8.DecodeLastRuneInString(needle)
	for off := 0; off <= len(haystack)-len(needle); {
		idx := strings.Index(haystack[off:], needle)
		if idx < 0 {
			return false
		}
		pos := off + idx
		end := pos + len(needle)
		leftOK := pos == 0 || !isWordRune(firstNeedle)
		if !leftOK {
			prev, _ := utf8.DecodeLastRuneInString(haystack[:pos])
			leftOK = !isWordRune(prev)
		}
		rightOK := end == len(haystack) || !isWordRune(lastNeedle)
		if !rightOK {
			next, _ := utf8.DecodeRuneInString(haystack[end:])
			rightOK = !isWordRune(next)
		}
		if leftOK && rightOK {
			return true
		}
		_, size := utf8.DecodeRuneInString(haystack[pos:])
		if size <= 0 {
			size = 1
		}
		off = pos + size
	}
	return false
}

func cmpOr(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// criterionLines are e's criteria as lines: the ledger's entries, else its done_when as pending ones.
func criterionLines(e SuperviseEntry) []SuperviseCriterionLine {
	list := e.Criteria
	if len(list) == 0 {
		for _, text := range e.DoneWhen {
			list = append(list, SuperviseCriterion{Text: text, State: "pending"})
		}
	}
	out := make([]SuperviseCriterionLine, len(list))
	for i, c := range list {
		out[i] = SuperviseCriterionLine{N: i + 1, Text: c.Text, State: criterionState(c.State),
			Evidence: strings.Join(strings.Fields(c.Evidence), " "), By: criterionBy(c.By)}
	}
	return out
}

func criterionState(s string) string {
	switch s {
	case "met":
		return "met"
	case "not_met":
		return "not met"
	}
	return "pending"
}

// criterionBy names who recorded a criterion's reading without the ids.
func criterionBy(by string) string {
	switch kind, _, _ := strings.Cut(by, ":"); kind {
	case "agent":
		return "the Agent"
	case "supervisor":
		return "the supervisor"
	default:
		return by // hub, judge
	}
}

// RenderSuperviseBlock renders an individual block.
func RenderSuperviseBlock(b SuperviseBlock) string { return render("assistant/supervise_block", b) }
