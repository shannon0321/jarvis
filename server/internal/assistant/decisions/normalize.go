package decisions

import (
	"bytes"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

const (
	maxDedupeKey     = 200
	maxStateHash     = 128
	maxTitle         = 200
	maxSummary       = 600
	maxLabel         = 40
	maxFacts         = 8
	maxFactKey       = 40
	maxFactValue     = 200
	maxActions       = 6
	maxActionLabel   = 24
	maxURL           = 2048
	maxPayload       = 16 << 10
	maxRef           = 512
	maxID            = 128
	maxAnswerText    = 500
	maxNote          = 500
	maxSummaryOut    = 1000
	maxEvidence      = 10
	maxEvidenceNote  = 500
	minSnoozeSeconds = 300
	maxSnoozeSeconds = 7 * 24 * 3600
	defaultSnooze    = 2 * 3600
	maxBatch         = 20
)

var (
	sourcePattern = lazyre.New(`^[a-z0-9][a-z0-9._-]{0,63}$`)
	actionPattern = lazyre.New(`^[a-z0-9][a-z0-9_.-]{0,31}$`)
)

var (
	riskLevels     = []string{"", "low", "medium", "high"}
	actionStyles   = []string{"primary", "secondary", "danger", "quiet"}
	picks          = []string{PickRelayMain, PickSnooze, PickDismiss}
	resumePolicies = []string{ResumeAuto, ResumeWakeSupervisor, ResumeWakeWorker, ResumeWakeMain, ResumeNone}
	withdrawals    = []string{WithdrawResolvedExternally, WithdrawCancelledExternally, WithdrawObsolete}
	outcomes       = []string{OutcomeCompleted, OutcomeRejected, OutcomeCancelled, OutcomeFailed, OutcomeNeedsOwnerRetry}
)

func hasControl(s string) bool {
	return strings.ContainsFunc(s, func(r rune) bool { return unicode.IsControl(r) })
}

// text cleans one untrusted line: no terminal escapes, no line breaks, no surrounding space; too long is an error.
func text(name, s string, max int, required bool) (string, *Error) {
	s = strings.Join(strings.Fields(textfmt.StripTerminalEscapes(s)), " ")
	if required && s == "" {
		return "", invalid(name + " is required")
	}
	if utf8.RuneCountInString(s) > max {
		return "", invalid(name + " is too long")
	}
	return s, nil
}

// id checks an identifier that names something elsewhere: no control characters or surrounding space.
func id(name, s string, max int) *Error {
	if len(s) > max || hasControl(s) || strings.TrimSpace(s) != s {
		return invalid(name + " must be at most " + strconv.Itoa(max) + " characters without control characters or surrounding spaces")
	}
	return nil
}

func webLink(name, s string) (string, *Error) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", nil
	}
	u, err := url.Parse(s)
	if len(s) > maxURL || err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || hasControl(s) {
		return "", invalid(name + " must be an http(s) link")
	}
	return s, nil
}

func validSource(source string) *Error {
	if !sourcePattern.MatchString(source) {
		return invalid("source must be 1 to 64 lower-case letters, digits, dots, underscores or hyphens")
	}
	return nil
}

func validKey(key string) *Error {
	if key == "" || utf8.RuneCountInString(key) > maxDedupeKey || hasControl(key) || strings.TrimSpace(key) != key {
		return invalid("dedupe_key must be 1 to 200 characters without control characters or surrounding spaces")
	}
	return nil
}

// normalizeCard checks and cleans card c; only Persona's own questions (internal) may answer with a pick.
func normalizeCard(c Card, internal bool) (Card, *Error) {
	var e *Error
	if c.Title, e = text("card.title", c.Title, maxTitle, true); e != nil {
		return Card{}, e
	}
	if c.SourceLabel, e = text("card.source_label", c.SourceLabel, maxLabel, false); e != nil {
		return Card{}, e
	}
	if c.Category, e = text("card.category", c.Category, maxLabel, false); e != nil {
		return Card{}, e
	}
	if c.Summary, e = text("card.summary", c.Summary, maxSummary, false); e != nil {
		return Card{}, e
	}
	if c.DeepLink, e = webLink("card.deep_link", c.DeepLink); e != nil {
		return Card{}, e
	}
	if !slices.Contains(riskLevels, c.RiskLevel) {
		return Card{}, invalid("card.risk_level must be low, medium or high")
	}
	if len(c.Facts) > maxFacts {
		return Card{}, invalid("card.facts holds at most 8 facts")
	}
	for i := range c.Facts {
		if c.Facts[i].K, e = text("card.facts.k", c.Facts[i].K, maxFactKey, true); e != nil {
			return Card{}, e
		}
		if c.Facts[i].V, e = text("card.facts.v", c.Facts[i].V, maxFactValue, true); e != nil {
			return Card{}, e
		}
	}
	if len(c.Actions) == 0 || len(c.Actions) > maxActions {
		return Card{}, invalid("card.actions must hold 1 to 6 actions")
	}
	seen := map[string]bool{}
	for i := range c.Actions {
		a := &c.Actions[i]
		if !actionPattern.MatchString(a.ID) || seen[a.ID] {
			return Card{}, invalid("each action needs a distinct id of 1 to 32 lower-case letters, digits, dots, underscores or hyphens")
		}
		seen[a.ID] = true
		limit := maxActionLabel
		if internal && a.OnPick == PickAnswer {
			limit = maxAnswerText
		}
		if a.Label, e = text("card.actions.label", a.Label, limit, true); e != nil {
			return Card{}, e
		}
		if a.Style == "" {
			a.Style = "secondary"
		}
		if !slices.Contains(actionStyles, a.Style) {
			return Card{}, invalid("card.actions.style must be primary, secondary, danger or quiet")
		}
		if !slices.Contains(picks, a.OnPick) && (!internal || a.OnPick != PickAnswer && a.OnPick != PickRelease) {
			return Card{}, invalid("card.actions.on_pick must be relay_main, snooze or dismiss")
		}
		switch {
		case a.OnPick != PickSnooze:
			a.SnoozeSeconds = 0
		case a.SnoozeSeconds == 0:
			a.SnoozeSeconds = defaultSnooze
		case a.SnoozeSeconds < minSnoozeSeconds || a.SnoozeSeconds > maxSnoozeSeconds:
			return Card{}, invalid("card.actions.snooze_seconds must be 300 to 604800")
		}
	}
	if c.Recommend != "" && !seen[c.Recommend] {
		return Card{}, invalid("card.recommend must name one of the card's actions")
	}
	return c, nil
}

func normalizeUpsert(source, key string, in UpsertRequest) (UpsertRequest, *Error) {
	if e := validSource(source); e != nil {
		return in, e
	}
	if e := validKey(key); e != nil {
		return in, e
	}
	in.StateHash = strings.TrimSpace(in.StateHash)
	if in.StateHash == "" || len(in.StateHash) > maxStateHash || hasControl(in.StateHash) {
		return in, invalid("state_hash must be 1 to 128 characters")
	}
	card, e := normalizeCard(in.Card, source == InternalSource)
	if e != nil {
		return in, e
	}
	in.Card = card
	if len(in.Payload) > maxPayload && source != InternalSource { // a release card carries a chat's line
		return in, invalid("payload must be at most 16 KiB of JSON")
	}
	if p := bytes.TrimSpace(in.Payload); len(p) == 0 || bytes.Equal(p, []byte("null")) {
		in.Payload = nil
	}
	for _, f := range []struct {
		name string
		v    *string
		max  int
	}{{"todo_id", &in.TodoID, maxID}, {"external_ref", &in.ExternalRef, maxRef}, {"inbox_item_id", &in.InboxItemID, maxID}} {
		if e := id(f.name, *f.v, f.max); e != nil {
			return in, e
		}
	}
	if in.ResumePolicy == "" {
		in.ResumePolicy = ResumeAuto
	}
	if !slices.Contains(resumePolicies, in.ResumePolicy) {
		return in, invalid("resume_policy must be auto, wake_supervisor, wake_worker, wake_main or none")
	}
	return in, nil
}

func normalizeWithdraw(in WithdrawRequest) (WithdrawRequest, *Error) {
	if in.Resolution == "" {
		in.Resolution = WithdrawObsolete
	}
	if !slices.Contains(withdrawals, in.Resolution) {
		return in, invalid("resolution must be resolved_externally, cancelled_externally or obsolete")
	}
	var e *Error
	in.EvidenceSummary, e = text("evidence_summary", in.EvidenceSummary, maxSummaryOut, false)
	return in, e
}

func normalizeComplete(in CompleteRequest) (CompleteRequest, *Error) {
	if in.ID == "" {
		return in, invalid("id is required")
	}
	if !slices.Contains(outcomes, in.Outcome) {
		return in, invalid("outcome must be completed, rejected, cancelled, failed or needs_owner_retry")
	}
	var e *Error
	if in.Summary, e = text("summary", in.Summary, maxSummaryOut, false); e != nil {
		return in, e
	}
	if len(in.Evidence) > maxEvidence {
		return in, invalid("evidence holds at most 10 entries")
	}
	for i := range in.Evidence {
		ev := &in.Evidence[i]
		if ev.Kind, e = text("evidence.kind", ev.Kind, maxLabel, false); e != nil {
			return in, e
		}
		if ev.Note, e = text("evidence.note", ev.Note, maxEvidenceNote, true); e != nil {
			return in, e
		}
		if ev.URL, e = webLink("evidence.url", ev.URL); e != nil {
			return in, e
		}
	}
	return in, nil
}
