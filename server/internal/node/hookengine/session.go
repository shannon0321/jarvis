package hookengine

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/hookwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type promptInput struct {
	Prompt string `json:"prompt"`
}

// ValidPromptTransform is the one rule for a rewritten prompt, typed or delivered: it still says something.
func ValidPromptTransform(raw json.RawMessage) bool {
	var update promptInput
	return json.Unmarshal(raw, &update) == nil && strings.TrimSpace(update.Prompt) != ""
}

// KeepsPrompt says whether a transform leaves a prompt as it was typed, blanks around it aside.
func KeepsPrompt(transform json.RawMessage, typed string) bool {
	var update promptInput
	return json.Unmarshal(transform, &update) == nil && strings.TrimSpace(update.Prompt) == strings.TrimSpace(typed)
}

func (e *Engine) Submit(ctx context.Context, session hookwire.SessionContext, text string) (string, error) {
	in := promptInput{Prompt: text}
	raw, _ := json.Marshal(in)
	result, err := e.Run(ctx, hookwire.Invocation{Event: hookwire.UserInputSubmit, Session: session, Payload: raw}, ValidPromptTransform)
	if err != nil {
		return "", err
	}
	switch result.Action {
	case hookwire.Deny, hookwire.AskOwner, hookwire.AskSupervisor:
		if result.Reason != "" {
			return "", errors.New(result.Reason)
		}
		return "", errors.New(result.RuleID)
	}
	if result.TransformPayload != nil {
		_ = json.Unmarshal(result.TransformPayload, &in)
	}
	return hookwire.WithContext(in.Prompt, result.InjectContext), nil
}

type outboundPrompt struct {
	hash [sha256.Size]byte
	at   time.Time
}

// MarkOutbound joins the outbound transport and Claude's native callback for one submission.
func (e *Engine) MarkOutbound(session, text string, at time.Time) {
	e.outbound.Store(session, outboundPrompt{sha256.Sum256([]byte(strings.TrimSpace(text))), at})
}

func (e *Engine) TakeOutbound(session, text string) bool {
	if value, ok := e.outbound.Load(session); ok {
		p := value.(outboundPrompt)
		if time.Since(p.at) > 2*time.Minute {
			e.outbound.CompareAndDelete(session, p)
		} else if p.hash == sha256.Sum256([]byte(strings.TrimSpace(text))) {
			return e.outbound.CompareAndDelete(session, p)
		}
	}
	return false
}

type turnPhase struct {
	turn proto.TurnState
	open bool
	idle bool
}

type turnTracker struct {
	mu   sync.Mutex
	last map[string]turnPhase
}

// Observe derives notifications from authoritative session state and suppresses repeated snapshots.
func (e *Engine) Observe(ctx context.Context, row proto.Session, session func() hookwire.SessionContext) {
	next := turnPhase{idle: row.Status == proto.StatusIdle || row.Status == proto.StatusDone}
	next.open = row.Status == proto.StatusWorking || row.Status == proto.StatusBlocked
	if row.Facets != nil && row.Facets.Turn != nil {
		next.turn = *row.Facets.Turn
		next.open = next.turn.Open
	}
	next.idle = next.idle && !next.open
	e.turns.mu.Lock()
	before, seen := e.turns.last[row.SessionID]
	if e.turns.last == nil {
		e.turns.last = make(map[string]turnPhase)
	}
	e.turns.last[row.SessionID] = next
	e.turns.mu.Unlock()
	if next == before {
		return
	}
	turnChanged := next.turn.ID != "" && (!before.open || before.turn.ID != "") &&
		(next.turn.ID != before.turn.ID || !next.turn.StartedAt.Equal(before.turn.StartedAt))
	info := session()
	notify := func(event hookwire.Event, turnID string) {
		payload, _ := json.Marshal(struct {
			TurnID string `json:"turn_id,omitempty"`
			Status string `json:"status"`
		}{turnID, row.Status})
		e.evaluator.Report(ctx, hookwire.Invocation{Plane: hookwire.Node, Event: event, Session: info, Payload: payload})
	}
	if before.open && (!next.open || turnChanged) {
		notify(hookwire.TurnEnd, before.turn.ID)
	}
	if next.open && (!before.open || turnChanged) || seen && turnChanged {
		notify(hookwire.TurnStart, next.turn.ID)
		if !next.open {
			notify(hookwire.TurnEnd, next.turn.ID)
		}
	}
	if next.idle && (!before.idle || turnChanged) {
		notify(hookwire.SessionIdle, next.turn.ID)
	}
}
