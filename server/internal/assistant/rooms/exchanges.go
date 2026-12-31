package rooms

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	w "github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/roomstore"
)

// callOf verifies the pinned address independently of answer correlation.
func callOf(l roomstore.Line) (recipients []Mention, answer, text string, typed bool) {
	switch l.Kind {
	case w.RoomKindSaid:
		b := saidBody(l)
		if b.Outcome == "" || b.Outcome == w.RoomOutcomeMessage {
			recipients = addressed(l, taskURLs.ReplaceAllString(b.Text, " ")).calls
		}
		return recipients, b.Answers, b.Text, b.Outcome != ""
	case w.RoomKindRoomTask:
		var a w.RoomTaskAction
		if !l.Assistant || json.Unmarshal(l.Body, &a) != nil || !a.Known() || a.Op == w.RoomTaskStepOp {
			return
		}
		if (a.Op == w.RoomTaskCreate || a.Op == w.RoomTaskHandoff) && a.To != nil && a.To.Kind == w.RoomActorAssistant {
			to := addressed(l, taskURLs.ReplaceAllString(a.Text, " ")).calls
			if len(to) == 1 && to[0].Side == a.To.Side {
				recipients = to
			}
		}
		return recipients, a.Answers, a.Text, true
	}
	return
}

// taskCalls attaches the current snapshot only to applied requests and
// replies. A human request starts a fresh local chain within the same task.
func (b taskBook) taskCalls() map[string]roomstore.Line {
	calls := map[string]roomstore.Line{}
	for _, t := range b.tasks {
		root := t.history[0]
		var evidence int64
		for _, l := range t.history {
			switch l.Kind {
			case w.RoomKindSaid:
				if to, _, _, _ := callOf(l); !l.Assistant && len(to) > 0 {
					root = l
				}
			case w.RoomKindRoomTask:
				var a w.RoomTaskAction
				_ = json.Unmarshal(l.Body, &a)
				if a.Op == w.RoomTaskUpdate || a.Op == w.RoomTaskStepOp {
					evidence = l.Seq
				}
				if a.Answers == "" && (a.To == nil || a.To.Kind != w.RoomActorAssistant) {
					continue
				}
				l.Task, l.Chain, l.Stopped, l.EvidenceSeq = &t.RoomTaskSummary, root.ID, root.Stopped, evidence
				calls[l.ID] = l
			}
		}
	}
	return calls
}

func (d *Domain) turnTalk(ctx context.Context, r roomstore.Room, me string) ([]roomstore.Line, error) {
	talk, err := d.store().Talk(ctx, r.ID, talkLines)
	if err != nil {
		return nil, err
	}
	var b taskBook
	if slices.ContainsFunc(talk, func(l roomstore.Line) bool { return l.Kind == w.RoomKindRoomTask }) {
		b, err = d.taskBook(ctx, r, me, "")
		if err != nil {
			return nil, err
		}
	}
	return b.exchanges(talk), nil
}

// exchanges follows earlier, verified answer links only. Neither a quote
// nor a task pointer transfers control to another exchange.
func (b taskBook) exchanges(talk []roomstore.Line) []roomstore.Line {
	tasks := b.taskCalls()
	type call struct {
		to      []Mention
		root    string
		stopped bool
	}
	type request struct{ chain, sender, recipient, text string }
	calls := map[string]call{}
	seen := map[request]int64{}
	evidence := map[string]int64{}
	out := talk[:0]
	for _, l := range talk {
		if l.Kind == w.RoomKindRoomTask {
			var ok bool
			l, ok = tasks[l.ID]
			if !ok {
				continue
			}
		}
		to, answer, text, typed := callOf(l)
		if l.Kind == w.RoomKindSaid {
			if parent, ok := calls[answer]; ok && l.Assistant && slices.ContainsFunc(parent.to, func(m Mention) bool { return m.Side == l.Side }) {
				l.Chain, l.Stopped = parent.root, parent.stopped
			} else if len(to) > 0 {
				l.Chain = l.ID
			}
		}
		if len(to) > 0 && l.Seq > 0 {
			calls[l.ID] = call{to, l.Chain, l.Stopped}
			if l.Assistant {
				for _, m := range to {
					k := request{l.Chain, l.Side, m.Side, strings.Join(strings.Fields(text), " ")}
					progress := max(evidence[l.Chain], l.EvidenceSeq)
					if prev, ok := seen[k]; ok && prev == progress {
						l.Repeated = true
					}
					seen[k] = progress
				}
			}
		} else if l.Chain != "" && typed && l.Kind == w.RoomKindSaid && saidBody(l).Outcome == w.RoomOutcomeMessage {
			evidence[l.Chain] = l.Seq
		}
		out = append(out, l)
	}
	return out
}

func (d *Domain) exchangeRoot(ctx context.Context, r roomstore.Room, me, id string) (string, bool, error) {
	talk, err := d.turnTalk(ctx, r, me)
	if err != nil {
		return "", false, err
	}
	for _, l := range talk {
		if l.ID == id {
			return l.Chain, l.Stopped, nil
		}
	}
	return "", false, nil
}

func (d *Domain) exchangeStopped(ctx context.Context, r roomstore.Room, me, id string) (bool, error) {
	_, stopped, err := d.exchangeRoot(ctx, r, me, id)
	return stopped, err
}

func localCall(l roomstore.Line, me string) bool {
	to, _, _, _ := callOf(l)
	return l.Seq > 0 && slices.ContainsFunc(to, func(m Mention) bool { return m.Side == me })
}

func (d *Domain) stopExchange(ctx context.Context, room, id string, stop bool) error {
	r, me, err := d.openRoom(ctx, room)
	if err != nil {
		return err
	}
	if !d.TasksReady(r, me) {
		return Fail(w.CodeRoomTasksUnavailable, nil)
	}
	talk, err := d.turnTalk(ctx, r, me)
	if err != nil {
		return err
	}
	for _, l := range talk {
		if l.ID != id || !localCall(l, me) {
			continue
		}
		if err := d.store().StopExchange(ctx, room, l.Chain, stop); err != nil {
			return err
		}
		d.atWork(room, func(s *live) {
			_, call, _ := strings.Cut(s.mine, ":")
			if !stop {
				s.recheck() // a command that ran on for it can still bring the reply
			} else if slices.ContainsFunc(talk, func(t roomstore.Line) bool { return t.ID == call && t.Chain == l.Chain }) {
				s.over()
			}
		})
		d.touched()
		if !stop {
			d.tell(room)
		}
		return nil
	}
	return Fail(w.CodeRoomUnknown, nil)
}
