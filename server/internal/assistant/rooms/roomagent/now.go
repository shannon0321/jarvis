package roomagent

import (
	"context"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/assistant/rooms"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
	"github.com/shannon0321/jarvis/server/internal/turnmodel"
)

// TurnEnded releases the room queue. The queue drains the persisted
// response before it can admit another call, including after restart.
func (d *Domain) TurnEnded(session string) {
	if _, ok := d.RoomOf(session); ok {
		d.deps.Rooms().Free(session)
	}
}

var errUnavailable = errors.New("room session unavailable")

// Finish publishes only the terminal answer of the admitted room input.
// An idle inventory may precede the transcript on the wire.
func (d *Domain) Finish(ctx context.Context, session, room, line, answers string, posted bool) error {
	if posted {
		return nil
	}
	id := rooms.DeliveryID(room, line, answers)
	seen, err := d.deps.Conversations.Look(ctx, session)
	if err != nil {
		return err
	}
	// A command can finish during the transcript read. Its notice becomes
	// a wake only when the planner responds, possibly in a later revision.
	var answer reply
	var revision int64
	if seen.Row != nil {
		revision = seen.Row.Rev
		answer, err = d.readReply(ctx, session, id)
		if err != nil {
			return err
		}
		seen, err = d.deps.Conversations.Look(ctx, session)
		if err != nil {
			return err
		}
	}
	if d.sessionGone(session, seen) {
		return d.publish(ctx, session, room, id, answers, "")
	}
	row := seen.Row
	if row == nil {
		return errUnavailable
	}
	// A private wake also occupies the session. Only verified public
	// work can recover the room binding.
	stable := row.Rev == revision
	if !d.idle(row) {
		if stable && answer.latest {
			d.deps.Rebind(session, id)
		}
		return rooms.ErrBusy
	}
	if !stable {
		return rooms.ErrIncomplete
	}
	if answer.stopped {
		return nil
	}
	if answer.latest {
		if answer.toolAt.After(row.UpdatedAt) {
			return rooms.ErrIncomplete
		}
		// A terminal row can be the only outcome. It must postdate this input.
		if !answer.inputAt.IsZero() && row.UpdatedAt.After(answer.inputAt) {
			if row.TurnInterrupted || row.Status == proto.StatusInterrupted || row.TurnErrorKind == proto.TurnErrorStopped {
				return nil
			}
			answer.failed = answer.failed || row.TurnError != ""
		}
		if answer.awaiting && !answer.failed {
			return rooms.ErrIncomplete
		}
	}
	text, _ := textfmt.CutPromptEcho(answer.text)
	if answer.failed || utf8.RuneCountInString(text) > assistantwire.RoomTextMax {
		text = ""
	} else if text == prompts.RoomSilent {
		if answer.pending {
			return rooms.ErrIncomplete
		}
		return nil
	}
	return d.publish(ctx, session, room, id, answers, text)
}

type reply struct {
	text                              string
	inputAt, toolAt                   time.Time
	latest, stopped, failed, awaiting bool
	pending                           bool // a command launched by this input can still wake it
}

// readReply walks toward older input until it finds the admitted delivery.
// A later private message cannot supply either the answer or its outcome.
func (d *Domain) readReply(ctx context.Context, session, id string) (reply, error) {
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	before := 0
	scan := replyScan{reply: reply{latest: true, awaiting: true}}
	for {
		items, more, err := d.deps.Page(ctx, session, before)
		if err != nil {
			return reply{}, err
		}
		if scan.page(items, id) {
			return scan.reply, nil
		}
		if !more || len(items) == 0 || items[0].Seq <= 0 || before > 0 && items[0].Seq >= before {
			return reply{}, errors.New("room input not yet visible")
		}
		before = items[0].Seq
	}
}

// A page can split a turn anywhere. Keep one outcome per wake batch and the
// task transitions needed to trace it back to the admitted input.
type replyScan struct {
	reply
	outcome bool
	inBatch bool
	work    []replyTask
}

type replyTask struct {
	id        string
	launch    bool
	cancelAll bool
	wake      bool
	response  *reply // only on the last notice consumed by one planner response
}

// Only a non-daemon command launched by a tool can extend the public input.
func command(it proto.Item) replyTask {
	if turnmodel.HasNoticeCode(it, proto.NoticeCodeServerRestart) {
		return replyTask{cancelAll: true}
	}
	if it.Facets == nil || it.Facets.Task == nil {
		return replyTask{}
	}
	task := it.Facets.Task
	if task.Kind != proto.TaskKindShell || task.BackgroundKind == proto.BackgroundTaskKindDaemon {
		return replyTask{}
	}
	switch task.Status {
	case proto.TaskStatusRunning:
		if !it.Wake && (it.Kind == proto.KindToolUse || it.Kind == proto.KindToolResult) {
			return replyTask{id: task.ID, launch: true}
		}
	case proto.TaskStatusCompleted, proto.TaskStatusFailed, proto.TaskStatusCancelled:
		return replyTask{id: task.ID}
	}
	return replyTask{}
}

// Replay in launch order. Every wake in a batch must belong to this input
// before its response or any commands it launches can become public.
func (s *replyScan) resume() {
	running := make(map[string]bool)
	public, owned := true, true
	for i := len(s.work) - 1; i >= 0; i-- {
		step := s.work[i]
		if step.launch {
			if public {
				running[step.id] = true
			}
			continue
		}
		if step.wake {
			owned = owned && running[step.id]
		}
		// Completion belongs to the command even during a private response.
		if step.cancelAll {
			clear(running)
		} else {
			delete(running, step.id)
		}
		if step.response != nil {
			public, owned = owned, true
			if public && !s.stopped {
				s.reply = *step.response
			}
		}
	}
	s.pending = s.latest && len(running) > 0
	s.latest = s.latest && public
}

func (s *replyScan) page(items []proto.Item, id string) bool {
	for i := len(items) - 1; i >= 0; i-- {
		it := items[i]
		if it.Role == "user" && it.Kind == proto.KindText && !it.Queued && !it.Wake {
			source := prompts.ItemSource(it)
			if source != nil && source.Kind == proto.SourceRoom && source.TurnID == id {
				if !s.outcome && it.TurnEndedAt != nil {
					s.awaiting = false
				}
				s.resume()
				s.inputAt = it.TS
				return true
			}
			*s = replyScan{reply: reply{awaiting: true}}
			continue
		}
		step := command(it)
		if it.Wake {
			// Scanning backwards, all wakes up to the previous planner
			// step contributed to the same response, even across pages.
			step.wake = true
			if !s.inBatch {
				step.response = new(s.reply)
				s.inBatch = true
			}
			s.work = append(s.work, step)
			s.reply, s.outcome = reply{latest: s.latest, awaiting: true}, false
			continue
		}
		if it.Role == "assistant" {
			switch it.Kind {
			case proto.KindText, "", proto.KindThinking, proto.KindToolUse:
				s.inBatch = false
			}
		}
		if step.id != "" || step.cancelAll {
			s.work = append(s.work, step)
		}
		if turnmodel.IsInterruptedNotice(it) {
			s.stopped = true
		}
		if s.outcome {
			continue
		}
		if it.TurnEndedAt != nil || it.Kind == proto.KindTurnDuration {
			s.awaiting = false
		}
		switch {
		case it.Kind == proto.KindNotice && turnmodel.HasNoticeCode(it, proto.NoticeCodeRuntimeError) && !turnmodel.IsTranscriptUnlinked(it):
			s.outcome, s.failed, s.awaiting = true, true, false
		case it.Role == "assistant" && it.Kind == proto.KindToolUse:
			s.outcome = true
			if s.awaiting {
				s.toolAt = it.TS
			}
		case it.Role == "assistant" && !it.Narration && (it.Kind == proto.KindText || it.Kind == ""):
			s.outcome, s.text, s.failed = true, strings.TrimSpace(it.Text), it.IsError
			s.awaiting = s.awaiting && !s.failed && s.text == ""
		}
	}
	return false
}

func (d *Domain) publish(ctx context.Context, session, room, id, line, text string) error {
	chats := d.deps.Rooms()
	view, ok, err := chats.OfSession(ctx, session)
	if err != nil {
		return err
	}
	if !ok || view.ID != room {
		return errors.New("room session binding unavailable")
	}
	if view.State != assistantwire.RoomStateOpen {
		return nil
	}
	if strings.TrimSpace(text) == "" {
		text = i18n.T(d.deps.Lang(ctx), "assistant-roomagent.failed", i18n.Args{"name": i18n.Verbatim(view.Me.Assistant)})
	}
	text, err = d.outgoing(ctx, session, room, text)
	if err != nil {
		// A policy refusal settles this delivery.
		d.deps.Logf("rooms: %s: outgoing reply refused", room)
		return nil
	}
	_, err = chats.Send(ctx, rooms.Say{Room: room, Text: text, OnceID: id, Answers: line, Outcome: view.FinalOutcome(text)})
	switch rooms.CodeOf(err) {
	case assistantwire.CodeRoomLineSecret, assistantwire.CodeRoomTaskConflict:
		return nil // A permanent refusal must not stall the next call.
	}
	return err
}

// Changed invalidates the activity reported for each chat.
func (d *Domain) Changed() {
	d.mu.Lock()
	d.changes++
	clear(d.told)
	d.mu.Unlock()
}

// Unlisted ends the initial list grace period for a session previously
// observed on this connection. Its disappearance is a reason to check.
func (d *Domain) Unlisted(session string) {
	room, ok := d.RoomOf(session)
	if !ok {
		return
	}
	d.mu.Lock()
	if _, opened := d.opened[session]; opened {
		d.opened[session] = openedChat{room: room}
	}
	d.mu.Unlock()
	d.deps.Rooms().Idle(room, session, rooms.Terminal{Missing: true})
}

// Listed tells each chat what its conversation on a computer's list is at. A chat that waits for a conversation that is
// at nothing now is freed here too: a turn the owner stopped ends with no TurnEnded. While nothing changes it reads no
// database: lists come several times a second, and everything every page shows waits behind them.
func (d *Domain) Listed(list []proto.Session) {
	ctx := context.Background()
	for i := range list {
		c := &list[i]
		room, ok := d.RoomOf(c.SessionID)
		if !ok {
			continue
		}
		d.say(c.SessionID, d.at(ctx, room, c.SessionID, c))
		if d.idle(c) {
			evidence := rooms.Terminal{Revision: c.Rev, Updated: c.UpdatedAt, Status: c.Status, Failure: c.TurnError, Kind: c.TurnErrorKind, Interrupted: c.TurnInterrupted}
			if c.CompletedAt != nil {
				evidence.Completed = *c.CompletedAt
			}
			d.deps.Rooms().Idle(room, c.SessionID, evidence)
		}
	}
}

func (d *Domain) idle(c *proto.Session) bool {
	return working(c) == "" && !c.Starting && !d.deps.Card(c.SessionID)
}

// WaitsChanged says that a card opened or closed, or a question did: every chat is told anew.
func (d *Domain) WaitsChanged() {
	d.mu.Lock()
	d.questions = nil
	d.questionsAt++
	d.mu.Unlock()
	d.run(&d.nows, d.showAll)
}

func (d *Domain) showAll(ctx context.Context) {
	list, err := d.deps.Rooms().List(ctx)
	if err != nil {
		d.deps.Logf("rooms: %v", err)
		return
	}
	for _, r := range list {
		if r.Session == "" || r.State != assistantwire.RoomStateOpen {
			continue
		}
		if seen, err := d.deps.Conversations.Look(ctx, r.Session); err == nil {
			d.say(r.Session, d.at(ctx, r.ID, r.Session, seen.Row))
		}
	}
}

// say tells the chat of conversation session what it is at, unless it was told that since the chats last changed.
func (d *Domain) say(session, doing string) {
	if doing != "" {
		id := d.deps.PublicTurn(session)
		if id == "" {
			return
		}
		line := rooms.AnsweredLine(id)
		if line != "" {
			doing += ":" + line
		}
	}
	d.telling.Lock()
	defer d.telling.Unlock()
	d.mu.Lock()
	last, told := d.told[session]
	changes := d.changes
	d.mu.Unlock()
	if told && last == doing {
		return
	}
	d.deps.Rooms().Doing(session, doing)
	d.mu.Lock()
	defer d.mu.Unlock()
	if changes == d.changes {
		d.told[session] = doing
	}
}

// at is what the conversation session of chat room is at, c its row in its computer's list, nil for none.
func (d *Domain) at(ctx context.Context, room, session string, c *proto.Session) string {
	if d.deps.PublicTurn(session) == "" {
		return ""
	}
	if d.deps.Card(session) || d.questioned(ctx, room) {
		return assistantwire.RoomAsking
	}
	if c == nil {
		return ""
	}
	return working(c)
}

// questioned says that a question of chat room waits for the owner, read once after they change.
func (d *Domain) questioned(ctx context.Context, room string) bool {
	d.mu.Lock()
	chats, at := d.questions, d.questionsAt
	d.mu.Unlock()
	if chats == nil {
		read, err := d.deps.Asked(ctx)
		if err != nil {
			d.deps.Logf("rooms: %v", err)
			return false
		}
		if chats = read; chats == nil {
			chats = map[string]bool{}
		}
		d.mu.Lock()
		if at == d.questionsAt {
			d.questions = chats
		}
		d.mu.Unlock()
	}
	return chats[room]
}

// working is what c's turn is at, "" when none runs.
func working(c *proto.Session) string {
	switch {
	case c.Status == proto.StatusBlocked:
		return assistantwire.RoomAsking
	case c.Status != proto.StatusWorking:
		return ""
	case c.Facets != nil && c.Facets.TurnPhase == proto.TurnPhaseExecuting:
		return assistantwire.RoomChecking
	}
	return assistantwire.RoomThinking
}
