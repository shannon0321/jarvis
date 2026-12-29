package commandinput

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/screen"
)

const (
	defaultRetention = 24 * time.Hour
	outcomeTimeout   = 5 * time.Second
	langWait         = 2 * time.Second
)

// Clock supplies timestamps for expiry and retention checks.
type Clock interface {
	Now() time.Time
}

type utcClock struct{}

func (utcClock) Now() time.Time { return time.Now().UTC() }

// OutcomeStore reads the recorded terminal status of a previously persisted interaction.
type OutcomeStore interface {
	InteractionOutcome(ctx context.Context, id string) (status string, res *proto.Resolution, err error)
}

// Dependencies configures a command-input lifecycle tracker.
type Dependencies struct {
	Store     func() OutcomeStore
	Clock     Clock
	Retention time.Duration
}

// EndedCard names a pending command-input card that is no longer active and how to record its end.
type EndedCard struct {
	ID     string
	Status string
}

// Tracker tracks finished command-input cards and reconciles listed or pending cards against
// durable outcomes, expiry, and session background-task state.
type Tracker struct {
	store     func() OutcomeStore
	clock     Clock
	retention time.Duration

	mu    sync.Mutex
	ended map[string]time.Time
}

// New creates a Tracker with UTC clock and 24-hour in-memory retention by default.
func New(deps Dependencies) *Tracker {
	clk := deps.Clock
	if clk == nil {
		clk = utcClock{}
	}
	ret := deps.Retention
	if ret <= 0 {
		ret = defaultRetention
	}
	return &Tracker{
		store:     deps.Store,
		clock:     clk,
		retention: ret,
		ended:     map[string]time.Time{},
	}
}

// Card formats a node's command-input card in the owner's language while preserving its single
// secret required field and stripping any node-supplied always-allow metadata.
func Card(l i18n.Lang, ix proto.Interaction) proto.Interaction {
	var in proto.CommandInput
	_ = json.Unmarshal(ix.ToolInput, &in)
	ix.ToolTitle = i18n.T(l, "command-input.tool")
	if in.Prompt != "" {
		ix.Summary = i18n.T(l, "command-input.summary", i18n.Args{"prompt": in.Prompt})
	} else {
		ix.Summary = i18n.T(l, "command-input.summary_plain")
	}
	label := in.Prompt
	if label == "" {
		label = i18n.T(l, "command-input.field")
	}
	ix.Fields = []proto.Field{{
		Key:         proto.CommandInputField,
		Label:       label,
		Placeholder: i18n.T(l, "command-input.placeholder"),
		Secret:      true,
	}}
	ix.AlwaysKeys, ix.AlwaysLabel, ix.AlwaysHonored, ix.AlwaysScope = nil, "", nil, ""
	return ix
}

// Error localizes a node's command-input refusal into an i18n error while keeping prompt_changed
// and unrelated errors intact.
func Error(err error) error {
	var re *rpc.Error
	if !errors.As(err, &re) {
		return err
	}
	switch re.Code {
	case "command_input_line":
		var d struct {
			Problem string `json:"problem"`
		}
		_ = json.Unmarshal(re.Data, &d)
		switch d.Problem {
		case "empty", "too_long", "not_text", "control":
			return i18n.Err("command-input.line_" + d.Problem)
		}
		return i18n.Err("command-input.line_control")
	case "command_input_unreachable":
		return i18n.Err("command-input.unreachable")
	case "command_input_refused":
		return i18n.Err("command-input.refused_plain")
	case "command_input_unconfirmed":
		return i18n.Err("command-input.unconfirmed")
	}
	return err
}

// HasCard reports whether any interaction in cards is a command-input card.
func HasCard(cards []proto.Interaction) bool {
	for _, ix := range cards {
		if proto.IsCommandInputCard(ix) {
			return true
		}
	}
	return false
}

// Lang reads the owner's language once when cards contains a command-input card.
func Lang(cards []proto.Interaction, read func(context.Context) i18n.Lang) i18n.Lang {
	if !HasCard(cards) || read == nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), langWait)
	defer cancel()
	return read(ctx)
}

// IsPromptChanged reports whether err is the node's prompt_changed refusal.
func IsPromptChanged(err error) bool {
	var re *rpc.Error
	return errors.As(err, &re) && re.Code == screen.PromptChanged
}

// TerminalStatus reports whether status permanently ends a command-input card.
// "cancelled" is excluded because startup recovery marks interrupted pending cards cancelled
// before a node reconnects with a genuinely waiting command.
func TerminalStatus(status string) bool {
	switch status {
	case "resolved", "dismissed", "expired", "failed":
		return true
	}
	return false
}

// MarkEnded remembers a finished command-input card in memory so a reconnecting or older node
// cannot re-introduce the same prompt card.
func (t *Tracker) MarkEnded(id string) {
	if id == "" {
		return
	}
	now := t.clock.Now()
	t.mu.Lock()
	defer t.mu.Unlock()
	t.pruneLocked(now)
	t.ended[id] = now
}

// ShouldSkipListed reports whether a card received in codex.interactions must not be kept pending
// because it lacks a prompt, is expired, already durably finished, or belongs to an ended command/session.
func (t *Tracker) ShouldSkipListed(ctx context.Context, ix proto.Interaction, sess *proto.Session) bool {
	now := t.clock.Now()
	if proto.IsCommandInputCard(ix) {
		var in proto.CommandInput
		if json.Unmarshal(ix.ToolInput, &in) != nil || screen.CommandPrompt(in.Prompt) == "" {
			return true // The retired runner also treated punctuation at the end of quiet output as a prompt.
		}
		if !ix.ExpiresAt.IsZero() && !now.Before(ix.ExpiresAt) {
			t.MarkEnded(ix.ID)
			return true
		}
		if t.isEndedLockedCheck(ix.ID, now) {
			return true
		}
		if sess != nil && TaskEnded(ix, *sess) {
			t.MarkEnded(ix.ID)
			return true
		}
		if TerminalStatus(t.outcomeStatus(ctx, ix.ID)) {
			t.MarkEnded(ix.ID)
			return true
		}
		return false
	}
	if isOneShotQuestionID(ix.ID) && t.outcomeStatus(ctx, ix.ID) == "resolved" {
		return true
	}
	return false
}

// EndedPending returns pending command-input cards that have expired or whose session/task has
// ended according to the latest machine session snapshot.
func (t *Tracker) EndedPending(pending []proto.Interaction, sessions []proto.Session) []EndedCard {
	if len(pending) == 0 {
		return nil
	}
	byID := make(map[string]proto.Session, len(sessions))
	for i := range sessions {
		byID[sessions[i].SessionID] = sessions[i]
	}
	now := t.clock.Now()
	var out []EndedCard
	for _, ix := range pending {
		if !proto.IsCommandInputCard(ix) {
			continue
		}
		if !ix.ExpiresAt.IsZero() && !now.Before(ix.ExpiresAt) {
			out = append(out, EndedCard{ID: ix.ID, Status: "expired"})
			continue
		}
		if sess, ok := byID[ix.SessionID]; ok && TaskEnded(ix, sess) {
			out = append(out, EndedCard{ID: ix.ID, Status: "cancelled"})
		}
	}
	return out
}

// TaskEnded reports whether a command-input card's session is offline/interrupted or its named
// background task has already moved out of the running set into an ended state.
func TaskEnded(ix proto.Interaction, sess proto.Session) bool {
	if !proto.IsCommandInputCard(ix) {
		return false
	}
	if sess.Status == proto.StatusOffline || sess.Status == proto.StatusInterrupted {
		return true
	}
	var in proto.CommandInput
	if json.Unmarshal(ix.ToolInput, &in) != nil || strings.TrimSpace(in.Task) == "" {
		return false
	}
	task := strings.TrimSpace(in.Task)
	if hasBackgroundTask(sess.Background, task) {
		return false
	}
	if hasBackgroundTask(sess.BackgroundEnded(), task) {
		return true
	}
	if sess.Facets != nil && sess.Facets.BackgroundTasks != nil {
		ended := false
		for _, item := range sess.Facets.BackgroundTasks.Items {
			if !taskMatches(item.ID, task) {
				continue
			}
			if item.Status == proto.BackgroundTaskStatusRunning {
				return false
			}
			switch item.Status {
			case proto.BackgroundTaskStatusCompleted, proto.BackgroundTaskStatusFailed, proto.BackgroundTaskStatusStopped:
				ended = true
			}
		}
		if ended {
			return true
		}
	}
	return false
}

func (t *Tracker) isEndedLockedCheck(id string, now time.Time) bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.pruneLocked(now)
	_, ok := t.ended[id]
	return ok
}

func (t *Tracker) pruneLocked(now time.Time) {
	for id, at := range t.ended {
		if now.Sub(at) > t.retention {
			delete(t.ended, id)
		}
	}
}

func (t *Tracker) outcomeStatus(ctx context.Context, id string) string {
	if t.store == nil {
		return ""
	}
	st := t.store()
	if st == nil {
		return ""
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, outcomeTimeout)
		defer cancel()
	}
	status, _, err := st.InteractionOutcome(ctx, id)
	if err != nil {
		return ""
	}
	return status
}

func isOneShotQuestionID(id string) bool {
	return strings.HasPrefix(id, "cxq_") || strings.HasPrefix(id, "clq_")
}

func hasBackgroundTask(tasks []proto.BackgroundTask, task string) bool {
	for _, item := range tasks {
		if taskMatches(item.ID, task) {
			return true
		}
	}
	return false
}

func taskMatches(id, task string) bool {
	return id == task || strings.HasSuffix(id, "/"+task)
}
