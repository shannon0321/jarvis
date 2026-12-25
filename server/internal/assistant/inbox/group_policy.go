package inbox

import (
	"sort"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/connector"
)

const (
	groupOpenMax      = 10                 // open events supplied to fallback grouping, independently of done events
	groupDoneMax      = 6                  // recent done events supplied to fallback grouping, independently of open events
	groupDoneFor      = 3 * 24 * time.Hour // how long a done event is still listed
	groupDoneCountMax = 50                 // done non-direct-chat events at or above it are not candidates; direct-chat done events are exempt
	groupDMJoinWithin = 2 * time.Hour
)

// SameConversation: an event's thread is the conversation's, or one under it (the conversation's thread followed by
// a separator, not more of its id).
func SameConversation(event, thread string) bool {
	if event == thread {
		return true
	}
	if !strings.HasPrefix(event, thread) {
		return false
	}
	c := event[len(thread)]
	return !('a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || c == '_' || c == '-')
}

// FallbackEventTitle removes a redundant conversation-name prefix only when a real title remains.
func FallbackEventTitle(title, where string) string {
	title = strings.TrimSpace(title)
	if where == "" {
		return title
	}
	rest, ok := strings.CutPrefix(title, where+"：") // i18n-ignore: the connector's fallback title separator, matched as written
	if !ok {
		return title
	}
	if rest = strings.TrimSpace(rest); rest != "" {
		return rest
	}
	return title
}

// joinDMFallback rewrites fallback-new entries in a direct chat into the most recently active supplied candidate.
// UpdatedAt is the latest message activity, never the handling clock. Under b.mu, before foldNoise.
func joinDMFallback(connectorID string, t connector.InboxThing, plan *Grouping, items map[string]GroupCandidate, now time.Time) {
	if plan.Model || len(plan.Candidates) == 0 {
		return
	}
	hasNew := false
	for _, e := range plan.Events {
		if e.Existing == "" {
			hasNew = true
			break
		}
	}
	if !hasNew {
		return
	}
	direct := t.Kind == kindDM
	cutoff := now.Add(-groupDMJoinWithin)
	var target *GroupCandidate
	for _, id := range plan.Candidates {
		it, ok := items[id]
		if !ok || it.Connector != connectorID || !SameConversation(it.Thread, t.Thread) {
			continue
		}
		if it.Kind == kindDM {
			direct = true
		}
		if it.UpdatedAt.Before(cutoff) {
			continue
		}
		if target == nil || it.newerThan(*target) {
			target = &it
		}
	}
	if !direct || target == nil {
		return
	}

	// Keep the first participating entry's place in the plan and append later messages in plan order. An ordinary
	// assignment to the target joins the same append and contributes the returned thing's rule floor in putEvent.
	out := plan.Events[:0]
	joined := -1
	for _, e := range plan.Events {
		fresh := e.Existing == ""
		if !fresh && e.Existing != target.ID {
			out = append(out, e)
			continue
		}
		if joined < 0 {
			e.Existing = target.ID
			joined = len(out)
			out = append(out, e)
		} else {
			out[joined].Messages = append(out[joined].Messages, e.Messages...)
		}
		if fresh {
			if e.Tier == "" {
				out[joined].RuleFloorDefault = true
			} else {
				out[joined].RuleFloor = HigherTier(out[joined].RuleFloor, e.Tier)
			}
		} else {
			out[joined].DMAssigned = true
		}
	}
	joinedEvent := &out[joined]
	joinedEvent.Continues = ""
	joinedEvent.Reopen = nil // a done target follows putEvent's default reopen path
	joinedEvent.Title, joinedEvent.Summary, joinedEvent.Tier, joinedEvent.Reason = "", "", "", ""
	joinedEvent.Urgent = false
	joinedEvent.DMJoined = true
	plan.Events = out
}

// foldNoise keeps noise one event per atom: the noise a plan opens goes into the
// conversation's open noise event, or into one new event for all of it; an existing noise event never takes what
// the model sorts higher (that opens its own event instead). A rewritten direct-chat join and a planned existing done
// event pass through unchanged. Under b.mu.
func foldNoise(connectorID, thread string, plan *Grouping, items map[string]GroupCandidate) {
	var open *GroupCandidate // the conversation's open noise event
	for _, it := range items {
		if it.Connector == connectorID && it.Thread == thread && it.Open && it.Tier == string(connector.TierNoise) &&
			(open == nil || it.newerThan(*open)) {
			open = &it
		}
	}
	out := plan.Events[:0:0]
	noise := -1
	for _, e := range plan.Events {
		cur := ""
		if e.Existing != "" {
			if it, ok := items[e.Existing]; ok {
				if e.DMJoined || !it.Open || e.Settled != "" { // a settled event is filed as itself (putEvent)
					out = append(out, e)
					continue
				}
				cur = it.Tier
			}
		}
		if cur == string(connector.TierNoise) && e.Tier != "" && e.Tier != string(connector.TierNoise) {
			e.Existing = "" // a noise event is not escalated: the rest is an event of its own
		}
		isNoise := e.Tier == string(connector.TierNoise) || e.Tier == "" && cur == string(connector.TierNoise)
		if isNoise {
			if noise >= 0 {
				out[noise].Messages = append(out[noise].Messages, e.Messages...)
				continue
			}
			if e.Existing == "" && open != nil {
				e.Existing, e.Continues = open.ID, ""
			}
			noise = len(out)
		}
		out = append(out, e)
	}
	plan.Events = out
}

// EventRuleTier is the tier the connector's rules give an event it wrote: extra's rule_tier, else its tier.
func EventRuleTier(t connector.InboxThing) string {
	if t.Extra != nil && connector.Tier(t.Extra.RuleTier).Known() {
		return t.Extra.RuleTier
	}
	if t.Tier.Known() {
		return string(t.Tier)
	}
	return ""
}

// HigherTier compares rule floors as noise < fyi < action, keeping a on an equal or unknown rank.
func HigherTier(a, b string) string {
	rank := func(tier string) int {
		switch tier {
		case string(connector.TierNoise):
			return 1
		case string(connector.TierFYI):
			return 2
		case string(connector.TierAction):
			return 3
		default:
			return 0
		}
	}
	if rank(b) > rank(a) {
		return b
	}
	return a
}

const kindDM = "dm"

// GroupCandidate contains only the event identity and activity needed by grouping.
type GroupCandidate struct {
	ID, Connector, Thread, Kind, Tier string
	UpdatedAt                         time.Time
	DoneAt                            *time.Time
	Open                              bool
	Count                             int
}

func (c GroupCandidate) newerThan(other GroupCandidate) bool {
	if !c.UpdatedAt.Equal(other.UpdatedAt) {
		return c.UpdatedAt.After(other.UpdatedAt)
	}
	return c.ID > other.ID
}

// GroupCandidateIDs orders open and recent done events separately, with independent limits.
func GroupCandidateIDs(source, thread string, now time.Time, candidates []GroupCandidate) []string {
	cutoff := now.Add(-groupDoneFor)
	var open, done []GroupCandidate
	for _, c := range candidates {
		if c.Connector != source || !SameConversation(c.Thread, thread) {
			continue
		}
		if c.Open {
			open = append(open, c)
		} else if c.DoneAt != nil && !c.DoneAt.Before(cutoff) && c.Tier != string(connector.TierNoise) &&
			(c.Kind == kindDM || c.Count < groupDoneCountMax) {
			done = append(done, c)
		}
	}
	newest := func(list []GroupCandidate) {
		sort.Slice(list, func(i, j int) bool { return list[i].newerThan(list[j]) })
	}
	newest(open)
	newest(done)
	var ids []string
	for _, c := range open[:min(len(open), groupOpenMax)] {
		ids = append(ids, c.ID)
	}
	for _, c := range done[:min(len(done), groupDoneMax)] {
		ids = append(ids, c.ID)
	}
	return ids
}
