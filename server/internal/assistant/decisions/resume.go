package decisions

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// pendingResume is one due resume decision resolved to its target conversation and ready for delivery.
type pendingResume struct {
	detail     proto.ResumedDecision
	row        managerstore.ExternalDecision
	todo       string
	recordTodo string
	target     string
	session    *Session
	internal   bool
	question   string
	answer     string
	last       string // what the to-do's worker said as it stopped (stoppedToWait): nobody was told of it
	custom     bool
	summary    string
}

// resumeBatch groups owner answers separately from external task notifications and
// aggregates multiple decisions targeting the same conversation into one <persona-decision-resumed /> wake.
// A to-do that is done or cancelled, or none bound for an external decision, is skipped without reviving anything.
// A question queued by the main conversation via decision_request always returns to the main conversation and keeps
// the owner's answer on its linked open to-do.
func (d *Domain) resumeBatch(ctx context.Context, st Store, rows []managerstore.ExternalDecision) {
	const mainAnswers = "main:answer" // the owner's own, apart from automatic outcome notifications
	var groupKeys []string
	groups := map[string][]pendingResume{}
	incomplete := map[string]bool{}
	for _, r := range rows {
		item, ok := d.prepareResume(ctx, st, r)
		if !ok {
			if r.ResumeTarget == "main" {
				incomplete[r.ResumeDeliveryID] = true
			}
			continue
		}
		key := "main"
		if item.session != nil {
			key = "agent:" + item.session.Machine + "/" + item.session.ID
		} else if item.internal {
			key = mainAnswers
			if r.ResumeTarget == "main" {
				key += "/" + r.ResumeDeliveryID
			}
		}
		if _, exists := groups[key]; !exists {
			groupKeys = append(groupKeys, key)
		}
		groups[key] = append(groups[key], item)
	}
	for _, key := range groupKeys {
		group := groups[key]
		msg, onceID := renderResumeGroup(group)
		msg = prompts.RenderDecisionWake(prompts.DecisionResumeWake, msg)
		details := make([]proto.ResumedDecision, 0, len(group))
		for _, it := range group {
			details = append(details, it.detail)
		}
		if key == mainAnswers {
			if err := bindMainWake(ctx, st, group, onceID); err != nil {
				d.d.Logf("decisions: reserve Main wake: %v", err)
				continue
			}
		} else if group[0].row.ResumeTarget == "main" {
			onceID = group[0].row.ResumeDeliveryID
			if incomplete[onceID] {
				continue // Sending a subset would consume the whole batch's once ID.
			}
		}
		err := d.d.Host.SendResume(ctx, group[0].session, msg, onceID, group[0].internal, details)
		if err != nil {
			d.d.Logf("decisions: wake %s for %d decision(s): %v", key, len(group), err)
			continue
		}
		d.settleBatch(ctx, st, group)
	}
}

// bindMainWake freezes the delivery identity before the first send. A lost
// settlement must retry the same wake even if more answers arrived meanwhile.
func bindMainWake(ctx context.Context, st Store, group []pendingResume, id string) error {
	return st.DecisionTransaction(ctx, func(tx *managerstore.DecisionTx) error {
		for i, it := range group {
			r, ok, err := tx.Decision(it.row.ID)
			if err != nil {
				return err
			}
			if !ok || r.ResumeStatus != deliveryPending || r.ResumeDeliveryID != it.row.ResumeDeliveryID {
				return errors.New("decision changed before delivery")
			}
			r.ResumeDeliveryID, r.ResumeTarget = id, "main"
			if err := tx.UpdateDecision(r); err != nil {
				return err
			}
			group[i].row = r
		}
		return nil
	})
}

// answerTo is r's question and what the owner chose on it, for the chat.
func answerTo(r managerstore.ExternalDecision, todo string) proto.ResumedDecision {
	var card Card
	_ = json.Unmarshal(r.Card, &card)
	out := proto.ResumedDecision{ID: r.ID, Question: card.Title, ActionID: r.ActionID, Answer: r.CustomText, Note: r.Note, TodoID: todo}
	if slices.ContainsFunc(card.Actions, func(a Action) bool { return a.ID == r.ActionID }) {
		out.Answer = answerOf(card, r.ActionID)
	}
	out.ResolvedAt, _ = r.ResumeTimes()
	return out
}

func (d *Domain) prepareResume(ctx context.Context, st Store, r managerstore.ExternalDecision) (pendingResume, bool) {
	todo, internal := r.TodoID, r.Source == InternalSource
	if todo == "" && !roomRef(r.Source, r.ExternalRef) {
		todo = d.matchTodo(ctx, r.ExternalRef)
	}
	mainRequest := internal && strings.HasPrefix(r.DedupeKey, mainRequestKeyPrefix)
	if todo == "" && !internal {
		d.settle(ctx, st, r, "", deliverySkipped, "no_todo")
		return pendingResume{}, false
	}
	route := TodoRoute{Found: true, Open: true} // a question of Persona's bound to no to-do goes back to the main conversation
	if todo != "" {
		var err error
		if route, err = d.d.Host.TodoRoute(ctx, todo); err != nil {
			d.d.Logf("decisions: read to-do %s for %s: %v", todo, r.ID, err)
			return pendingResume{}, false
		}
	}
	if !route.Found || !route.Open {
		if !mainRequest {
			d.settle(ctx, st, r, todo, deliverySkipped, "todo_closed")
			return pendingResume{}, false
		}
	}
	target, s := "main", (*Session)(nil)
	policy := r.ResumePolicy
	// A stored task question may still name an automatic or Agent target.
	// An owner answer always returns to Main before any task instruction.
	if internal {
		policy = ResumeWakeMain
	}
	if chats, ok := d.d.Host.(RoomHost); ok && mainRequest && todo == "" && roomRef(r.Source, r.ExternalRef) {
		if chat, found := chats.RoomSession(ctx, r.ExternalRef); found {
			target, s = "room", &chat
		}
	}
	switch policy {
	case ResumeWakeSupervisor:
		if route.Supervisor != nil {
			target, s = "supervisor", route.Supervisor
		}
	case ResumeWakeWorker:
		if route.Worker != nil {
			target, s = "worker", route.Worker
		}
	case ResumeAuto:
		if route.Supervisor != nil {
			target, s = "supervisor", route.Supervisor
		} else if route.Worker != nil {
			target, s = "worker", route.Worker
		}
	}
	var card Card
	_ = json.Unmarshal(r.Card, &card)
	var evidence []Evidence
	_ = json.Unmarshal(r.Evidence, &evidence)
	detail := answerTo(r, todo)
	detail.ExternalRef, detail.Status = r.ExternalRef, cmp.Or(r.WithdrawResolution, r.State)
	_, detail.ClosedAt = r.ResumeTimes()
	if internal {
		detail.Answer = cmp.Or(detail.Answer, r.OutcomeSummary)
	}
	if r.OutcomeSummary != "" && r.OutcomeSummary != detail.Answer {
		detail.Evidence = append(detail.Evidence, r.OutcomeSummary)
	}
	for _, e := range evidence {
		if e.Note != "" && e.Note != r.OutcomeSummary {
			detail.Evidence = append(detail.Evidence, e.Note)
		}
	}
	summary := r.OutcomeSummary
	if summary == "" && len(evidence) > 0 {
		summary = evidence[0].Note
	}
	if internal && r.State == StateCompleted {
		recordTodo := todo
		if !route.Found || !route.Open {
			recordTodo = ""
		}
		last := ""
		if recordTodo != "" && target != "worker" {
			last = route.Last
		}
		answer := cmp.Or(r.CustomText, r.OutcomeSummary)
		recorded := answer
		if r.Note != "" {
			recorded += " (" + r.Note + ")"
		}
		if rec, ok := d.d.Host.(Recorder); ok && recordTodo != "" && r.ResumeTarget == "" {
			reply := QuestionAnswer{ID: r.ID, Key: r.DedupeKey, Question: card.Title, Text: recorded,
				Recommended: card.Recommend != "" && r.ActionID == card.Recommend}
			if err := rec.RecordDecision(ctx, recordTodo, reply); err != nil {
				d.d.Logf("decisions: keep the answer to %s on to-do %s: %v", r.ID, recordTodo, err)
				return pendingResume{}, false // tried again with the next delivery
			}
		}
		return pendingResume{
			detail:     detail,
			row:        r,
			todo:       todo,
			recordTodo: recordTodo,
			target:     target,
			session:    s,
			internal:   true,
			question:   card.Title,
			answer:     answer,
			last:       last,
			custom:     r.ActionID == ActionCustom,
		}, true
	}
	return pendingResume{
		detail:   detail,
		row:      r,
		todo:     todo,
		target:   target,
		session:  s,
		question: card.Title,
		summary:  summary,
	}, true
}

func renderResumeGroup(group []pendingResume) (string, string) {
	if len(group) == 1 {
		it := group[0]
		if it.internal {
			return prompts.RenderDecisionAnswered(prompts.DecisionAnswered{
				ID:       it.row.ID,
				Question: it.question,
				Answer:   it.answer,
				Note:     it.row.Note,
				Todo:     it.recordTodo,
				Last:     it.last,
				Custom:   it.custom,
			}), it.row.ResumeDeliveryID
		}
		return prompts.RenderDecisionResumed(prompts.DecisionResumed{
			ID:       it.row.ID,
			Outcome:  cmp.Or(it.row.WithdrawResolution, it.row.State),
			Ref:      it.row.ExternalRef,
			Evidence: it.summary,
		}), it.row.ResumeDeliveryID
	}
	items := make([]prompts.DecisionBatchItem, 0, len(group))
	h := sha256.New()
	for _, it := range group {
		h.Write([]byte(it.row.ResumeDeliveryID + "\n"))
		if it.internal {
			items = append(items, prompts.DecisionBatchItem{
				ID:       it.row.ID,
				Question: it.question,
				Answer:   it.answer,
				Custom:   it.custom,
				Note:     it.row.Note,
				Todo:     it.recordTodo,
				Last:     it.last,
			})
		} else {
			items = append(items, prompts.DecisionBatchItem{
				ID:       it.row.ID,
				Question: it.question,
				Outcome:  cmp.Or(it.row.WithdrawResolution, it.row.State),
				Ref:      it.row.ExternalRef,
				Evidence: it.summary,
				Note:     it.row.Note,
				Todo:     it.todo,
			})
		}
	}
	return prompts.RenderDecisionResumedBatch(items), "dcrb_" + hex.EncodeToString(h.Sum(nil)[:12])
}

// settle records how r's wake ended, unless the decision moved on meanwhile (reopened, another closing).
func (d *Domain) settle(ctx context.Context, st Store, r managerstore.ExternalDecision, todo, status, target string) {
	now := d.now()
	err := st.DecisionTransaction(ctx, func(tx *managerstore.DecisionTx) error {
		cur, ok, err := tx.Decision(r.ID)
		if err != nil || !ok || cur.ResumeStatus != deliveryPending || cur.ResumeDeliveryID != r.ResumeDeliveryID {
			return err
		}
		cur.ResumeStatus, cur.ResumeTarget, cur.TodoID = status, target, cmp.Or(cur.TodoID, todo)
		if status == deliveryDelivered {
			cur.ResumedAt = &now
		}
		return tx.UpdateDecision(cur)
	})
	if err != nil {
		d.d.Logf("decisions: record the wake of %s: %v", r.ID, err)
		return
	}
	d.d.Changed(context.WithoutCancel(ctx))
}

// settleBatch records a delivered wake for every item in group inside one write transaction.
func (d *Domain) settleBatch(ctx context.Context, st Store, group []pendingResume) {
	now := d.now()
	err := st.DecisionTransaction(ctx, func(tx *managerstore.DecisionTx) error {
		for _, it := range group {
			cur, ok, err := tx.Decision(it.row.ID)
			if err != nil {
				return err
			}
			if !ok || cur.ResumeStatus != deliveryPending || cur.ResumeDeliveryID != it.row.ResumeDeliveryID {
				continue
			}
			cur.ResumeStatus, cur.ResumeTarget, cur.TodoID, cur.ResumedAt = deliveryDelivered, it.target, cmp.Or(cur.TodoID, it.todo), &now
			if err := tx.UpdateDecision(cur); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		d.d.Logf("decisions: record the wake of %d decisions: %v", len(group), err)
		return
	}
	d.d.Changed(context.WithoutCancel(ctx))
}
