package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/agents"
	"github.com/shannon0321/jarvis/server/internal/assistant/askroute"
	"github.com/shannon0321/jarvis/server/internal/assistant/ownerfence"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The tools on what the hub keeps: its
// interaction queue (interaction_answer), apps that take and return data (app.call
// interactions / inbox). The arguments, the rules and what the model reads are here.

// ---- interaction_answer (prompts/mcp/agents) ----

type interactionAnswer struct {
	SessionID     string          `json:"session_id"`
	InteractionID string          `json:"interaction_id"`
	Answers       json.RawMessage `json:"answers"`
	Reason        string          `json:"reason"`
}

// toolInteractionAnswer answers another agent's question for the user. The main conversation may also allow or deny
// another agent's permission request (answerToolApproval). A plan, a terminal dialog and, from any other conversation, a
// permission are the user's to decide, and an assistant conversation (this one among them) is never answered by the
// assistant.
func (s *Service) toolInteractionAnswer(ctx context.Context, self string, args json.RawMessage) (string, error) {
	var a interactionAnswer
	_ = json.Unmarshal(args, &a)
	return s.answerToolInteraction(ctx, self, a, "", nil)
}

func (s *Service) answerToolInteraction(ctx context.Context, self string, a interactionAnswer, targetMachine string, inScope func() bool) (string, error) {
	observer, observes := ownerfence.ObserverOf(ctx)
	var space *string
	if targetMachine == "" {
		name := s.agentCallerSpace(ctx, observer.Machine, self)
		space = &name
	}
	am, c, err := s.findAgentInSpace(ctx, targetMachine, a.SessionID, space)
	if err != nil {
		return "", err
	}
	id := strings.TrimSpace(a.InteractionID)
	leader := c.IsSupervisor() || s.isLeaderSession(am.ID, c.SessionID)
	main := inScope == nil && s.isMain(ctx, self)
	todo, routed := s.routedTo(id, self, !leader && main)
	errNotAssigned := errors.New("only the owner or the assigned adjudicator can answer that assistant conversation's interaction")
	if (leader && !main || c.Assistant) && !routed || c.SessionID == self {
		return "", errNotAssigned
	}
	var got struct {
		Interaction proto.Interaction `json:"interaction"`
		OK          bool              `json:"ok"`
		ownerfence.QuestionEnd
	}
	if err := s.appCall(ctx, AppInteractions, assistantwire.InteractionsGet, map[string]any{
		"interaction_id": id, "machine_id": am.ID, "session_id": c.SessionID,
	}, &got); err != nil {
		return "", err
	}
	if !got.OK {
		return "", got.ToolError(id)
	}
	ix := got.Interaction
	if ix.Kind == proto.IxScreen {
		// A terminal dialog (Claude's Bypass Permissions confirmation, a safety check): its card offers the user its
		// choices; it is never answered for them.
		return "", fmt.Errorf("interaction %s is a screen (a terminal dialog), only the user can answer it in the app, where its card offers its choices", ix.ID)
	}
	approval := ix.Kind != proto.IxQuestion
	if approval && (!main || reservedCard(ix) || !askroute.MainMayAnswer(ix)) {
		return "", fmt.Errorf("interaction %s is a %s (approval), only the user can answer it in the app", ix.ID, ix.Kind)
	}
	if leader && !routed && !approval {
		return "", errNotAssigned // a supervisor's own question is the owner's, whoever asks to answer it
	}
	if ix.MachineID != am.ID || ix.SessionID != c.SessionID {
		return "", fmt.Errorf("interaction %s belongs to another agent: machine=%s session_id=%s", ix.ID, ix.MachineID, ix.SessionID)
	}
	if time.Now().After(ix.ExpiresAt) {
		return "", fmt.Errorf("interaction %s expired", ix.ID)
	}
	if observes {
		ctx, err = s.supervisoryAction(ctx, observer.Machine, observer.Session, am.ID, c.SessionID, ix.CreatedAt)
		if err != nil {
			return "", err
		}
	}
	if approval {
		return s.answerToolApproval(ctx, c, ix, a)
	}
	answers, err := ownerfence.InteractionAnswers(ix, a.Answers)
	if err != nil {
		return "", err
	}
	if inScope != nil && !inScope() {
		return "", errLeaderScope
	}
	var res ownerfence.QuestionEnd
	if err := s.appCall(ctx, AppInteractions, assistantwire.InteractionsAnswer, map[string]any{"machine_id": ix.MachineID,
		"session_id": ix.SessionID, "interaction_id": ix.ID, "answers": answers, "reason": clip(oneLine(a.Reason), 120)}, &res); err != nil {
		return "", err
	}
	if !res.OK {
		return "", res.ToolError(ix.ID)
	}
	if routed {
		s.askAnswered(ctx, todo, self, ix, answers, a.Reason)
	}
	return agents.AnswerReceipt(c, am.ID, ix.Questions, answers), nil
}

// answerToolApproval allows or denies permission request ix of agent c for the user, as the main conversation decided.
func (s *Service) answerToolApproval(ctx context.Context, c proto.Session, ix proto.Interaction, a interactionAnswer) (string, error) {
	decision, err := ownerfence.ApprovalDecision(ix, a.Answers)
	if err != nil {
		return "", err
	}
	var res ownerfence.QuestionEnd
	if err := s.appCall(ctx, AppInteractions, assistantwire.InteractionsAnswer, map[string]any{"machine_id": ix.MachineID,
		"session_id": ix.SessionID, "interaction_id": ix.ID, "decision": decision, "reason": clip(oneLine(a.Reason), 400)}, &res); err != nil {
		return "", err
	}
	if !res.OK {
		return "", res.ToolError(ix.ID)
	}
	asked := clip(oneLine(permissionSummary(ix)), 400)
	return agents.AnswerReceipt(c, ix.MachineID, []proto.Question{{Question: asked}}, map[string]string{asked: ownerfence.ApprovalLabel(decision)}), nil
}
