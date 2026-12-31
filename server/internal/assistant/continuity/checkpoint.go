package continuity

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The checkpoint budgets for records other than standing Knowledge rules.
const (
	MainBytes   = 16 * 1024
	WorkerBytes = 3 * 1024
)

const (
	recoveryTurns = 4
	recoveryWait  = 1500 * time.Millisecond // a compaction hook waits on it
	handoffTurns  = 8
	handoffWait   = 10 * time.Second
	readAttempts  = 3 // the open work may move while its records are read
)

// Role is a conversation's part in the open work, which decides what it is given back.
type Role int

const (
	NoRole Role = iota // no records: a side conversation, a guest's, a former main conversation, a work machine's
	Main
	Worker
)

// Work is the open work one conversation answers for, read under one generation of its authority and specification.
type Work interface {
	Generation() string // "" when it could not be read
	State(context.Context) (state, finished []prompts.RecoveryEntry)
	Rules(context.Context) []prompts.RecoveryEntry
	Decisions(context.Context) (kept []prompts.RecoveryEntry, folded int)
	Knowledge(context.Context) []prompts.RecoveryEntry
}

// Transcript is the latest turns of a conversation and the history they are from. Partial: some could not be read.
type Transcript struct {
	Items   []proto.Item
	History string
	Partial bool
}

// Source reads what a checkpoint is made of.
type Source interface {
	// Role is r's part; false when it cannot be told now.
	Role(ctx context.Context, r Reader) (Role, bool)
	Work(ctx context.Context, r Reader) Work
	// Ledger is what goes on beside the to-dos of the main conversation r.
	Ledger(ctx context.Context, r Reader) Ledger
	Transcript(ctx context.Context, r Reader, turns int) (Transcript, error)
}

// Domain gives a conversation that lost its context the records it goes on from.
type Domain struct {
	source Source
	now    func() time.Time
}

func New(source Source, now func() time.Time) *Domain { return &Domain{source: source, now: now} }

var errUnread = errors.New("the records of the open work could not be read")

// records are r's under one generation of its open work: a change while they are read starts them again, and one that
// keeps changing gives none, never a mix.
func (d *Domain) records(ctx context.Context, r Reader, role Role, t Transcript) (prompts.CompactRecovery, error) {
	var out prompts.CompactRecovery
	out.Pins, out.Images = quotes(t.Items, r)
	for range readAttempts {
		work := d.source.Work(ctx, r)
		out.State, out.Finished = work.State(ctx)
		out.Rules = work.Rules(ctx)
		out.Decisions, out.FoldedDecisions = work.Decisions(ctx)
		out.Knowledge = work.Knowledge(ctx)
		if role == Main {
			out.State = append(out.State, d.source.Ledger(ctx, r).entries()...)
		}
		if g := work.Generation(); g == "" || ctx.Err() != nil {
			break
		} else if d.source.Work(ctx, r).Generation() == g {
			return out, nil
		}
	}
	return prompts.CompactRecovery{}, errUnread
}

func (d *Domain) transcript(ctx context.Context, r Reader, turns int, wait time.Duration) (Transcript, error) {
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	return d.source.Transcript(ctx, r, turns)
}

// Recover is the message that restores the records of r after compaction id, beside taken bytes of its budget used
// already. settled is false when they could not be read: they are still owed. A conversation without a role is owed
// none.
func (d *Domain) Recover(ctx context.Context, r Reader, id string, taken int) (text string, settled bool) {
	if id == "" || len(id) > 128 {
		return "", false
	}
	role, known := d.source.Role(ctx, r)
	if !known || role == NoRole {
		return "", known
	}
	budget := MainBytes
	if role == Worker {
		budget = WorkerBytes
	}
	t, err := d.transcript(ctx, r, recoveryTurns, recoveryWait)
	unquoted := err != nil || t.Partial
	if unquoted {
		t = Transcript{}
	}
	data, err := d.records(ctx, r, role, t)
	if err != nil {
		return "", false
	}
	data.ID, data.PinsUnavailable = id, unquoted
	return prompts.RenderBoundedCompactRecovery(data, budget-taken), true
}

// Handoff is a rollover of the main conversation: its id, why, how full the context was and the brief the segment it
// ends wrote ("" fields: it wrote none).
type Handoff struct {
	ID, Reason string
	Percent    int
	Brief      prompts.SessionRolloverBrief
}

// Seed is what the next segment starts with, and what the app shows of it.
type Seed struct {
	Rules         map[string]prompts.StandingRule
	Text          string
	TranscriptRef string
	Snapshot      *proto.SessionHandoff
}

// Handoff renders the seed of the segment that follows r's: the brief, the records a compaction restores, read now, and
// the last words of both sides.
func (d *Domain) Handoff(ctx context.Context, r Reader, h Handoff) (Seed, error) {
	if role, known := d.source.Role(ctx, r); !known || role != Main {
		return Seed{}, errUnread
	}
	t, err := d.transcript(ctx, r, handoffTurns, handoffWait)
	if err != nil {
		return Seed{}, err
	}
	records, err := d.records(ctx, r, Main, t)
	if err != nil {
		return Seed{}, err
	}
	// Standing rules always fit. Keep the original values for the delivery
	// receipt before escaping them for the model.
	rules := map[string]prompts.StandingRule{}
	for _, e := range records.Rules {
		if e.StandingPage != "" {
			rules[e.StandingPage] = prompts.StandingRule{Name: strings.TrimPrefix(e.Source, "knowledge/"), Rule: e.Text, Scope: e.Scope}
		}
	}
	records = records.Within(MainBytes)
	data := prompts.SessionRolloverHandoff{RolloverID: h.ID, PreviousSessionID: r.Session, TranscriptRef: transcriptRef(r, t.History),
		RolloverAt: d.now().UTC().Format(time.RFC3339), Reason: h.Reason, Brief: clean(h.Brief), Records: records.Sections(), Recent: excerpts(t.Items, records.Pins, r)}
	for _, it := range t.Items {
		data.WatermarkSeq = max(data.WatermarkSeq, it.Seq)
	}
	return Seed{Rules: rules, Text: prompts.RenderSessionRolloverHandoff(data), TranscriptRef: data.TranscriptRef, Snapshot: snapshot(data, h.Percent)}, nil
}

// snapshot is data as the app shows it: exactly what the next segment was given.
func snapshot(d prompts.SessionRolloverHandoff, percent int) *proto.SessionHandoff {
	h := &proto.SessionHandoff{Checkpoint: d.RolloverID, At: d.RolloverAt, Reason: d.Reason, ContextPercent: percent,
		Watermark: d.WatermarkSeq, Sections: []proto.HandoffSection{}}
	add := func(key string, lines ...string) {
		if text := strings.Join(lines, "\n"); strings.TrimSpace(text) != "" {
			h.Sections = append(h.Sections, proto.HandoffSection{Key: key, Text: text})
		}
	}
	add("summary", d.Brief.ActiveTasksSummary)
	add("choices", d.Brief.UserDecisionsVerbatim...)
	add("constraints", d.Brief.NonNegotiableRules...)
	add("waiting", d.Brief.WaitingForUser...)
	add("notes", d.Brief.Notes)
	var keys []string
	lines := map[string][]string{}
	stateKeys := map[string]string{"todo": "tasks", "agent": "agents", "decision": "pending", "followup": "followups"}
	for _, group := range d.Records {
		for _, e := range group.Entries {
			key := group.Kind
			switch key {
			case "state":
				kind, _, _ := strings.Cut(e.Source, "/")
				key = stateKeys[kind]
			case "finished":
				key = "tasks"
			case "folded":
				key = "decisions"
			case "images":
				key = "quotes"
			}
			if len(lines[key]) == 0 {
				keys = append(keys, key)
			}
			line := e.Text
			if e.Source != "" {
				line += " · " + e.Source
			}
			if e.Scope != "" {
				line += " · " + e.Scope
			}
			lines[key] = append(lines[key], line)
		}
	}
	for _, key := range keys {
		sep := "\n"
		if key == "tasks" {
			sep = "\n\n"
		}
		add(key, strings.Join(lines[key], sep))
	}
	add("excerpts", d.Recent...)
	add("pointer", d.TranscriptRef)
	return h
}
