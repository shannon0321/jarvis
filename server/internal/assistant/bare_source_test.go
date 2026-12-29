package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/rollover"
	"github.com/shannon0321/jarvis/server/internal/assistant/schedule"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/devicewire"
	"github.com/shannon0321/jarvis/server/internal/node/harness/agy"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const bareConversation = "aaaaaaaa-bbbb-4ccc-8ddd-eeeeeeeeeeee"

// bareSource is a main conversation that has handed over once. The node's own Antigravity reader reads its running
// stretch from files. While it is bare the reader looks into another store, which has a folder of the conversation's name
// and nothing in it: the page still names the history, and has no row.
type bareSource struct {
	s            *Service
	f            *fakeHub
	d            *managerstore.Store
	c            *managerstore.LogicalConversation
	earlier      *historyRuntime // the stretch before, lines 1 to 6
	store, other string
	steps        int
	rev          int64
	bare         bool
}

func newBareSource(t *testing.T) *bareSource {
	t.Helper()
	b := &bareSource{store: t.TempDir(), other: t.TempDir(), rev: 100}
	b.s, b.f, b.d, b.c, b.earlier = idleRolloverHistory(t)
	active, _ := b.c.Active()
	if err := b.d.ResolveConversationSwitch(t.Context(), b.c.MachineID, b.c.SessionID, active.ID, "accepted", ""); err != nil {
		t.Fatal(err)
	}
	setSettings(t, b.s, func(v *Settings) { v.MachineID, v.Main = b.c.MachineID, b.c.SessionID })
	for _, dir := range []string{filepath.Join(b.store, "brain", bareConversation, ".system_generated", "logs"), filepath.Join(b.other, "brain", bareConversation, "scratch")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	reader := agy.New(agy.Dependencies{})
	b.f.answerNode(DeviceSessionItems, func(machine string, raw json.RawMessage) (any, error) {
		var p agy.PageParams
		var of historyParams
		if err := errors.Join(json.Unmarshal(raw, &p), json.Unmarshal(raw, &of)); err != nil {
			return nil, err
		}
		switch of.SessionID {
		case b.c.SessionID:
			return b.earlier.page(machine, raw)
		case active.SessionID:
			ref := b.ref()
			if b.bare {
				ref.Root = b.other
			}
			h, err := reader.Read(ref)
			return h.Page(p), err
		}
		return json.RawMessage(`{"items":[],"has_more":false}`), nil // the next stretch, before its first line
	})
	return b
}

func (b *bareSource) ref() agy.Ref { return agy.Ref{Root: b.store, Conversation: bareConversation} }

// said adds lines to the transcript, the owner's and Persona's after "> ". client is the id a message was sent with.
func (b *bareSource) said(t *testing.T, client string, lines ...string) {
	t.Helper()
	f, err := os.OpenFile(filepath.Join(b.store, "brain", bareConversation, agy.TranscriptPath), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for _, text := range lines {
		kind, at := "PLANNER_RESPONSE", time.Date(2026, 1, 2, 10, 0, b.steps, 0, time.UTC)
		if input, ok := strings.CutPrefix(text, "> "); ok {
			kind, text = "USER_INPUT", input
			if client != "" {
				if err := b.ref().RecordClientInput(b.steps, agy.ClientInput{At: at, ID: client}); err != nil {
					t.Fatal(err)
				}
			}
		}
		line, _ := json.Marshal(map[string]any{"step_index": b.steps, "type": kind, "content": text, "created_at": at.Format(time.RFC3339), "status": "DONE"})
		if _, err := f.Write(append(line, '\n')); err != nil {
			t.Fatal(err)
		}
		b.steps++
	}
}

// look is the manager's look at the running stretch, as its loop takes one when the node's list moves.
func (b *bareSource) look(t *testing.T) error {
	t.Helper()
	active, _ := b.c.Active()
	b.rev++
	row := proto.Session{SessionID: active.SessionID, Assistant: true, Agent: "agy", Rev: b.rev}
	if b.bare {
		row.Rev = 0 // of a file that is not there
	}
	b.f.setSessions(b.c.MachineID, proto.Session{SessionID: b.c.SessionID, Assistant: true, Agent: "agy", Rev: 1}, row)
	return b.s.historySync(t.Context(), b.s.historyDB(t.Context()), b.c.MachineID, row)
}

// sees has the reader find the transcript or not, and the manager look.
func (b *bareSource) sees(t *testing.T, sees bool) {
	t.Helper()
	b.bare = !sees
	if err := b.look(t); (err == nil) != sees {
		t.Errorf("a look while the source finds its transcript %v: %v", sees, err)
	}
}

// page is what the main conversation shows when it is opened: a request of the hub's.
func (b *bareSource) page(t *testing.T) (page historyPage, rows []string) {
	t.Helper()
	params, _ := json.Marshal(historyParams{SessionID: b.c.SessionID, Turns: 10, VisibleExchanges: true})
	call, _ := json.Marshal(devicewire.NodeCall{MachineID: b.c.MachineID, Method: DeviceSessionItems, Params: params})
	out, _, err := (&logicalDevices{s: b.s}).Request(t.Context(), devicewire.MethodCall, call)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(out.(json.RawMessage), &page); err != nil {
		t.Fatal(err)
	}
	for _, it := range page.Items {
		text, _, _ := strings.Cut(strings.TrimSpace(it.Text), "\n")
		rows = append(rows, fmt.Sprintf("%d %s", it.Seq, text))
	}
	return page, rows
}

var earlierRows = []string{"1 question one", "2 answer one", "3 same words", "4 answer two", "5 same words", "6 answer three"}

// The owner answers a question while the source is bare. The chat shows everything that is stored, of this stretch and
// the one before, and says that it may lack something. The record of the answer goes after what was said last. Once the
// source finds its transcript, the message Main heard the answer by is there with its receipt, though Main was told
// something else before it replied.
func TestABareSourceHidesNothingOfTheMainConversation(t *testing.T) {
	b := newBareSource(t)
	ctx := t.Context()
	b.said(t, "", "> Look at the gateway.", "Done. One question for you.")
	b.sees(t, true)
	stored := append(slices.Clone(earlierRows), "7 Look at the gateway.", "8 Done. One question for you.")
	if page, rows := b.page(t); page.Partial || !slices.Equal(rows, stored) {
		t.Fatalf("before: %q, partial %v", rows, page.Partial)
	}

	b.sees(t, false)
	answer := []proto.ResumedDecision{{ID: "odc_route", Question: "Which route first?", ActionID: "o1", Answer: "The short one", Status: "completed"}}
	decisionsHost{b.s}.KeepAnswers(ctx, answer)
	if page, rows := b.page(t); !page.Partial || !slices.Equal(rows, stored) || intValue(page.ToSeq) != 8 {
		t.Errorf("without its transcript: %q to %d, partial %v", rows, intValue(page.ToSeq), page.Partial)
	}
	if items, _ := answeredIn(t, b.s, b.c.SessionID); len(items) != 1 || intValue(items[0].AfterSeq) != 8 {
		t.Errorf("%d records of the owner's answer, the first after %d", len(items), intValue(items[0].AfterSeq))
	}
	active, _ := b.c.Active()
	if h, err := b.d.ConversationHistory(ctx, b.c.MachineID, active.SessionID); err != nil || h.End() != 2 || h.Revision == 0 {
		t.Errorf("stored history: %+v, %v", h, err)
	}

	told := prompts.RenderDecisionWake(prompts.DecisionResumeWake, prompts.RenderDecisionAnswered(prompts.DecisionAnswered{ID: answer[0].ID, Question: answer[0].Question, Answer: answer[0].Answer}))
	if err := b.d.PutTranscriptReceipt(ctx, b.c.MachineID, b.c.SessionID, prompts.DecisionReceiptID(told), proto.TranscriptReceipt{Decisions: answer}); err != nil {
		t.Fatal(err)
	}
	b.said(t, "", "> "+told, "> A task reports.", "The short one, then.")
	b.sees(t, true)
	page, rows := b.page(t)
	if page.Partial || len(rows) != 11 || !slices.Equal(rows[:8], stored) || rows[9] != "10 A task reports." || rows[10] != "11 The short one, then." {
		t.Fatalf("with its transcript again: %q, partial %v", rows, page.Partial)
	}
	if in := prompts.DisplayInjection(page.Items[8]); in == nil || len(in.Decisions) != 1 || in.Decisions[0].ID != "odc_route" || in.Decisions[0].Answer != "The short one" {
		t.Errorf("the answer Main was told shows as %+v", in)
	}
}

// The manager's own reads decide something: who may do what, whether a run has answered, what goes to a chat app. The
// stored rows are of before, so none of them is given one, nor the end of the stretch before.
func TestTheManagerDecidesNothingByABareSource(t *testing.T) {
	b := newBareSource(t)
	ctx, main := t.Context(), b.c.SessionID
	run := schedule.Task{ID: "mail", Prompt: "Send the morning mail."}
	b.s.recordDirectOwnerInput(assistantwire.UserSpokeParams{SessionRef: SessionRef{MachineID: b.c.MachineID, SessionID: main}, Text: run.Prompt, ClientMsgID: "owner-message"})
	owners := func() bool { return b.s.mainOwnerInput(ctx, b.s.ownerInputRef(b.c.MachineID, main)).Seq != 0 }
	b.said(t, "owner-message", "> "+run.Prompt)
	b.sees(t, true)
	if !owners() {
		t.Fatal("the owner's own turn has not the owner's word")
	}

	b.said(t, "", "The mail is sent.", "> A task reports.")
	b.sees(t, false)
	if owners() {
		t.Error("a turn after the owner's has the owner's word")
	}
	if (scheduleHost{b.s}).SilentScheduledTurn(ctx, b.c.MachineID, main, run, true) {
		t.Error("the run that answered is judged silent")
	}
	if asked, answer, ok := b.s.channelLastTurn(ctx, b.c.MachineID, main); ok {
		t.Errorf("the chat apps are sent %q: %q", asked, answer)
	}
	if items, _, _, err := (busTranscript{s: b.s, machine: b.c.MachineID, session: main}).ItemsAfter(ctx, 7); err == nil {
		t.Errorf("a chat app's run reads %d rows and takes that for the end", len(items))
	}
	if _, err := (rolloverHost{b.s}).Checkpoint(ctx, rollover.CheckpointRequest{ID: "rov_next", MachineID: b.c.MachineID, SessionID: main}); err == nil {
		t.Error("an automatic handover gives the next stretch the rows of before as the latest")
	}

	b.sees(t, true)
	if owners() || (scheduleHost{b.s}).SilentScheduledTurn(ctx, b.c.MachineID, main, run, true) {
		t.Error("with its transcript the turn has the owner's word, or the run is silent")
	}
	if items, _, to, err := (busTranscript{s: b.s, machine: b.c.MachineID, session: main}).ItemsAfter(ctx, 9); err != nil || len(items) != 0 || to != 9 {
		t.Errorf("the end of the conversation: %d rows to %d, %v", len(items), to, err)
	}
}

// The same for a conversation that never handed over, where the owner may act through Main: an automated turn on a source
// that knows nothing, or that cannot be read, archives no Agent on the word of the owner's earlier message.
func TestAnAutomatedTurnHasNotTheOwnersWordForWantOfRows(t *testing.T) {
	s, f, _, source := historyFixture(t, func(string, ...any) {})
	ctx := t.Context()
	const main = "main-chat"
	setSettings(t, s, func(v *Settings) { v.MachineID, v.Main = "server", main })
	source.items = []proto.Item{
		{ID: "u1", Seq: 1, Role: "user", Kind: proto.KindText, Text: "Clean up what is done.", ClientMsgID: "owner-message"},
		{ID: "a2", Seq: 2, Role: "assistant", Kind: proto.KindText, Text: "On it."},
	}
	worker := proto.Session{SessionID: "coding-agent", MachineID: "server", Agent: "claude", Status: proto.StatusIdle}
	s.recordDirectOwnerInput(assistantwire.UserSpokeParams{SessionRef: SessionRef{MachineID: "server", SessionID: main}, Text: "Clean up what is done.", ClientMsgID: "owner-message"})
	s.recordDirectOwnerInput(assistantwire.UserSpokeParams{SessionRef: SessionRef{MachineID: "server", SessionID: worker.SessionID}, Text: "Keep this one open.", ClientMsgID: "to-the-worker"})
	bare := false
	f.answerNode(DeviceSessionItems, func(machine string, raw json.RawMessage) (any, error) {
		if bare {
			return map[string]any{"items": []proto.Item{}, "history": source.history, "has_more": false, "to_seq": 0}, nil
		}
		return source.page(machine, raw)
	})
	look := func(rev int64) {
		row := proto.Session{SessionID: main, Assistant: true, Agent: "agy", Rev: rev, Status: proto.StatusWorking}
		f.setSessions("server", row, worker)
		_ = s.historySync(ctx, s.historyDB(ctx), "server", row)
	}
	may := func() bool { return s.archiveGuard(ctx, "server", main, "server", worker, "coding-agent") == nil }
	look(100)
	if !may() {
		t.Fatal("the owner's own turn may not archive it")
	}
	source.items = append(source.items, proto.Item{ID: "r3", Seq: 3, Role: "user", Kind: proto.KindText, Text: "A task reports.", Source: &proto.MessageSource{Kind: proto.SourceSupervision}})
	bare = true
	look(0)
	if may() {
		t.Error("on a source without its transcript the automated turn may archive it")
	}
	bare, source.offline = false, true
	look(101)
	if may() {
		t.Error("on a source that cannot be read the automated turn may archive it")
	}
	source.offline = false
	look(102)
	if may() {
		t.Error("with its transcript the automated turn may archive it")
	}
}

// A switch the owner picks is refused while the source is bare: the stretch would end with its last stored line, and what
// was said since would never show. Nothing waits for it. Afterwards the stretch ends with all of it.
func TestNoHandoverStartsOnABareSource(t *testing.T) {
	b := newBareSource(t)
	ctx := t.Context()
	b.f.answerNode("assistant.segment.check", func(string, json.RawMessage) (any, error) {
		return segmentTarget{Registered: true, Engine: "claude", Prepare: true}, nil
	})
	b.f.answerNode("assistant.segment.prepare", func(string, json.RawMessage) (any, error) {
		return map[string]any{"session_id": "fresh", "prepared": true}, nil
	})
	for _, method := range []string{"assistant.segment.restore", "assistant.segment.retire"} {
		b.f.answerNode(method, func(string, json.RawMessage) (any, error) { return map[string]bool{"ok": true}, nil })
	}
	pick := func(id string) (*managerstore.LogicalConversation, error) {
		_, picked := b.s.beginLogicalSwitch(ctx, b.c.MachineID, b.c.SessionID, logicalSwitchRequest{OperationID: id, ExpectedEpoch: b.c.Epoch, MachineID: b.c.MachineID, Launcher: "claude"})
		c, err := b.d.LogicalConversation(ctx, b.c.MachineID, b.c.SessionID)
		if err == nil && picked == nil {
			err = b.s.advanceLogicalConversation(ctx, b.d, c)
			c, _ = b.d.LogicalConversation(ctx, b.c.MachineID, b.c.SessionID)
		}
		if err != nil {
			t.Fatal(err)
		}
		return c, picked
	}
	b.said(t, "", "> Look at the gateway.", "Done.")
	b.sees(t, true)
	b.sees(t, false)
	b.said(t, "", "> Where are my messages?", "Here, all of them.")
	if c, err := pick("while bare"); err == nil || err.Error() != logicalRefusal(ctx, "missing_generation").Error() || c.Switch != nil || len(c.Segments) != 2 {
		t.Fatalf("a handover began: %v, %+v", err, c)
	}
	b.sees(t, true)
	c, err := pick("afterwards")
	if err != nil || len(c.Segments) != 3 || intValue(c.Segments[1].FrozenEnd) != 4 {
		t.Fatalf("no handover at line 4: %v, %+v", err, c)
	}
	if _, rows := b.page(t); !slices.Contains(rows, "9 Where are my messages?") || !slices.Contains(rows, "10 Here, all of them.") {
		t.Errorf("what was said meanwhile is gone: %q", rows)
	}
}

// An older page read at a newer revision leaves the stored end unknown until the next look. What is stored still tells a
// bare source.
func TestABareSourceIsKnownWhileTheStoredEndIsNot(t *testing.T) {
	b := newBareSource(t)
	ctx := t.Context()
	active, _ := b.c.Active()
	b.said(t, "", "> Look at the gateway.", "Done.", "> And the proxy.", "Fine too.")
	b.sees(t, true)
	h, err := b.d.ConversationHistory(ctx, b.c.MachineID, active.SessionID)
	if err != nil {
		t.Fatal(err)
	}
	if err := b.d.PutConversationPage(ctx, managerstore.ConversationPage{MachineID: b.c.MachineID, SessionID: active.SessionID, History: h.History, ExpectedHistory: h.History, Revision: h.Revision + 1, ThroughSeq: 2}); err != nil {
		t.Fatal(err)
	}
	if h, err = b.d.ConversationHistory(ctx, b.c.MachineID, active.SessionID); err != nil || h.TailSeq != nil || h.End() != 4 {
		t.Fatalf("the stored end is known: %+v, %v", h, err)
	}
	b.sees(t, false)
	if page, rows := b.page(t); !page.Partial || !slices.Contains(rows, "10 Fine too.") {
		t.Errorf("the last exchange is gone: %q, partial %v", rows, page.Partial)
	}
}

// An undone last turn leaves the rows before it under the same name. The end goes back with it: that is no bare source.
func TestAnUndoneLastTurnMovesTheStoredEndBack(t *testing.T) {
	s, f, database, rt := historyFixture(t)
	ctx := t.Context()
	const machine, id = "server", "main-chat"
	row := proto.Session{SessionID: id, Assistant: true, Rev: 100}
	look := func() {
		t.Helper()
		row.Rev++
		f.setSessions(machine, row)
		if err := s.historySync(ctx, s.historyDB(ctx), machine, row); err != nil {
			t.Fatal(err)
		}
	}
	look()
	rt.items = rt.items[:4]
	look()
	if h, err := database.ConversationHistory(ctx, machine, id); err != nil || h.End() != 4 {
		t.Fatalf("stored history: %+v, %v", h, err)
	}
	var page historyPage
	outside := context.WithValue(ctx, logicalTransportKey{}, devicewire.NodeCall{MachineID: machine, Method: DeviceSessionItems})
	if err := s.call(outside, machine, DeviceSessionItems, historyParams{SessionID: id}, &page); err != nil || page.Partial || len(page.Items) != 4 || intValue(page.ToSeq) != 4 {
		t.Fatalf("page: %+v, %v", page, err)
	}
}
