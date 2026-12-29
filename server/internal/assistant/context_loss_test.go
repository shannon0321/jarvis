package assistant

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/history"
	"github.com/shannon0321/jarvis/server/internal/assistant/replylang"
	"github.com/shannon0321/jarvis/server/internal/assistant/rulefiles"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// noticeDevs is a fleet whose nodes take the board and the rule notices, its node calls answered by a fakeHub.
type noticeDevs struct{ *fleetDevs }

func (noticeDevs) NodeAnnounced(_, capability string) bool {
	return capability == nodeproto.MainBoard || capability == nodeproto.RuleNotice
}

// A conversation keeps its public id when its next native segment starts, whoever started it: the owner's engine
// switch here, a rollover the same way. That segment's context is empty, so nothing the segment before it was told
// counts as known: not the board, how to handle a signal, nor a to-do's notes. A changed rule is in the files it loads.
func TestANewSegmentIsToldAgainWhatTheOneBeforeItKnew(t *testing.T) {
	s, f, store, _ := historyFixture(t)
	// The history writer reads s.devs in the background while this test swaps it for one step at a time. Nothing here
	// reads what it would write, so it is held back for good.
	s.transcriptHistory = history.New(history.Dependencies{
		Source:    physicalSourceReader{remote: f.DeviceCall, available: s.conversationParamsAvailable, silent: s.nodeSilent},
		Available: s.conversationAvailable,
		After:     func(time.Duration) <-chan time.Time { return nil },
	})
	ctx := t.Context()
	const main = "main-chat"
	row := proto.Session{MachineID: "server", SessionID: main, Assistant: true, Status: proto.StatusIdle, Agent: "claude", Launcher: "claude"}
	f.setSessions("server", row)
	f.answerNode("assistant.segment.check", func(string, json.RawMessage) (any, error) {
		return segmentTarget{Registered: true, Engine: "claude", Prepare: true}, nil
	})
	f.answerNode("assistant.segment.prepare", func(string, json.RawMessage) (any, error) {
		return map[string]any{"session_id": "fresh", "prepared": true}, nil
	})
	for _, method := range []string{"assistant.segment.restore", "assistant.segment.retire"} {
		f.answerNode(method, func(string, json.RawMessage) (any, error) { return map[string]bool{"ok": true}, nil })
	}
	devs := noticeDevs{newFleetDevs()}
	devs.add("server", "server")
	devs.setSessions("server", []proto.Session{row})

	settings := s.settings(ctx) // what the conversation's rule files were written with
	s.ruleFiles.Render(ctx, "server", s.assistantRel(), rulefiles.Values{Notes: s.notesFor(ctx, settings), NotesRevision: settings.NotesRevision,
		Language: s.replyLang(ctx, s.hello(ctx).Locale), Fixed: replylang.Set(settings.ReplyLanguage)})
	s.ruleFiles.Wrote(ctx, "server", s.assistantRel())

	todo, err := s.createTaskTodo(ctx, "Migrate the export job", "goal", main, "", "")
	if err != nil {
		t.Fatal(err)
	}
	notes := strings.Repeat("Keep the old path behind a flag. ", 40)
	if _, err := s.editTodo(ctx, todo.ID, managerstore.TodoEdit{Notes: &notes}); err != nil {
		t.Fatal(err)
	}
	tell := func() ContextResult { // the next message's context, delivered
		s.devs = devs
		defer func() { s.devs = nil }()
		out := s.Context(ctx, ContextParams{MachineID: "server", SessionID: main})
		s.Context(ctx, ContextParams{MachineID: "server", SessionID: main, Ack: out.Receipts})
		return out
	}
	signal := func() bool { // whether the handling rule of a due check is left out as known
		entries := []prompts.SuperviseEntry{{ID: todo.ID, Kind: "check_due"}}
		s.supervise.seenRules.Confirm(s.supervise.seenRules.Prepare(main, entries))
		return entries[0].OmitRule
	}
	read := func(args map[string]any) string {
		args["id"] = todo.ID
		text, err := s.toolTodoGet(ctx, "server", main, mustJSON(args))
		if err != nil {
			t.Fatal(err)
		}
		return text
	}

	tell()
	about := "I work on the export service."
	setSettings(t, s, func(v *Settings) { v.Notes = &about })
	if out := tell(); !strings.Contains(out.RuleNotice, about) {
		t.Fatalf("the running segment was not told of the changed notes: %+v", out)
	}
	signal()
	read(map[string]any{"include_notes": true})
	if out := tell(); out.Board != "" || out.RuleNotice != "" || !signal() || !strings.Contains(read(map[string]any{}), "unchanged since you read them") {
		t.Fatalf("the running segment is told again what it knows: %+v", out)
	}

	if _, err := s.beginLogicalSwitch(ctx, "server", main, logicalSwitchRequest{OperationID: "next", ExpectedEpoch: 1, MachineID: "server", Launcher: "claude"}); err != nil {
		t.Fatal(err)
	}
	input, _ := json.Marshal(map[string]any{"session_id": main, "text": "Go on.", "client_msg_id": "go-on"})
	if _, handled, err := s.logicalCall(ctx, "server", DeviceAssistantSend, input); err != nil || !handled {
		t.Fatalf("queue the first message: handled=%v %v", handled, err)
	}
	c, err := store.LogicalConversation(ctx, "server", main)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.advanceLogicalConversation(ctx, store, c); err != nil {
		t.Fatal(err)
	}
	if c, err = store.LogicalConversation(ctx, "server", main); err != nil || c.Epoch != 2 || c.Segments[1].SessionID != "fresh" {
		t.Fatalf("the next segment did not start: %+v %v", c, err)
	}

	out := tell()
	if !strings.Contains(out.Board, "[Board] Open to-dos") {
		t.Errorf("the new segment did not get the whole board: %q", out.Board)
	}
	// Its rule files were written for it, with the notes as they are now: it reads them there and owes no block.
	prepared, _ := f.prepared[len(f.prepared)-1]["rules_md"].(string)
	if !strings.Contains(prepared, about) || out.RuleNotice != "" {
		t.Errorf("the new segment has the changed notes in its files=%v and is told %q", strings.Contains(prepared, about), out.RuleNotice)
	}
	if signal() {
		t.Error("the new segment was not told how to handle a due check")
	}
	if text := read(map[string]any{}); strings.Contains(text, "unchanged since you read them") {
		t.Errorf("the new segment is said to have read notes it never saw:\n%s", text)
	}
}

// The owner changes About me and picks another engine, with no message in between. The files are written for the segment
// to come, which reads the change there. A switch that is refused leaves the segment before it, which read the old files:
// it is told.
func TestAChangedRuleReachesTheSegmentThatGoesOn(t *testing.T) {
	refused := &rpc.Error{Code: "launcher_signed_out", Message: "sign in first", Data: json.RawMessage(`{"delivered":"none"}`)}
	for name, c := range map[string]struct {
		prepare, first error
		epoch          int64
	}{"accepted": {epoch: 2}, "not prepared": {prepare: refused, epoch: 1}, "first turn refused": {first: refused, epoch: 3}} {
		t.Run(name, func(t *testing.T) {
			s, f, store, _ := historyFixture(t)
			ctx := t.Context()
			const main = "main-chat"
			row := proto.Session{MachineID: "server", SessionID: main, Assistant: true, Status: proto.StatusIdle, Agent: "codex", Launcher: "codex", ContextTokens: 300_000}
			f.setSessions("server", row)
			rules := func() rulefiles.Values {
				settings := s.settings(ctx)
				return rulefiles.Values{Notes: s.notesFor(ctx, settings), NotesRevision: settings.NotesRevision,
					Language: s.replyLang(ctx, s.hello(ctx).Locale), Fixed: replylang.Set(settings.ReplyLanguage)}
			}
			s.ruleFiles.Render(ctx, "server", s.assistantRel(), rules())
			s.ruleFiles.Wrote(ctx, "server", s.assistantRel())
			told := func() string { // what the next message says of the rules, delivered
				text, receipt, _ := s.ruleFiles.Notice(ctx, "server", s.assistantRel(), main, rules(), false)
				s.ruleFiles.Delivered(ctx, "server", main, []assistantwire.ViewErrorReceipt{receipt})
				return text
			}
			f.answerNode("assistant.segment.check", func(string, json.RawMessage) (any, error) {
				return segmentTarget{Registered: true, Engine: "claude", Prepare: true}, nil
			})
			f.answerNode("assistant.segment.prepare", func(string, json.RawMessage) (any, error) {
				return map[string]any{"session_id": "fresh", "prepared": true}, c.prepare
			})
			f.answerNode(DeviceAssistantSend, func(string, json.RawMessage) (any, error) { return map[string]bool{"ok": true}, c.first })
			for _, method := range []string{"assistant.segment.restore", "assistant.segment.retire"} {
				f.answerNode(method, func(string, json.RawMessage) (any, error) { return map[string]bool{"ok": true}, nil })
			}

			if out := told(); out != "" {
				t.Fatalf("told of nothing new: %q", out)
			}
			about := "I work on the export service."
			setSettings(t, s, func(v *Settings) { v.Notes = &about })
			if _, err := s.beginLogicalSwitch(ctx, "server", main, logicalSwitchRequest{OperationID: "next", ExpectedEpoch: 1, MachineID: "server", Launcher: "claude"}); err != nil {
				t.Fatal(err)
			}
			advance := func() (switching bool, epoch int64) {
				conversation, err := store.LogicalConversation(ctx, "server", main)
				if err != nil {
					t.Fatal(err)
				}
				_ = s.advanceLogicalConversation(ctx, store, conversation)
				if conversation, err = store.LogicalConversation(ctx, "server", main); err != nil {
					t.Fatal(err)
				}
				return conversation.Switch != nil, conversation.Epoch
			}
			if switching, _ := advance(); switching != (c.prepare == nil) {
				t.Fatalf("a new segment waits for its first turn: %v", switching)
			} else if prepared, _ := f.prepared[len(f.prepared)-1]["rules_md"].(string); !strings.Contains(prepared, about) {
				t.Error("the files were not written for the next segment")
			} else if first := told(); switching && first != "" {
				t.Errorf("the new segment read the change in its files and is told again: %q", first)
			} else if !switching && !strings.Contains(first, about) {
				t.Errorf("the segment that goes on is told %q", first)
			}
			if c.prepare != nil {
				return
			}
			input, _ := json.Marshal(map[string]any{"session_id": main, "text": "Go on.", "client_msg_id": "go-on"})
			if _, handled, err := s.logicalCall(ctx, "server", DeviceAssistantSend, input); err != nil || !handled {
				t.Fatalf("queue the first message: handled=%v %v", handled, err)
			}
			if switching, epoch := advance(); switching || epoch != c.epoch {
				t.Fatalf("the first turn left the switch open=%v at epoch %d", switching, epoch)
			}
			if next := told(); strings.Contains(next, about) == (c.first == nil) {
				t.Errorf("the segment that goes on is told %q", next)
			}
		})
	}
}

// Every way a compaction shows makes the reader's memories forget, whatever its part: the recovery a compaction hook
// fetches, the one a side conversation asks for and gets no records with, and the session row of an Agent, whose node
// asks for nothing.
func TestACompactionIsForgottenHoweverItShows(t *testing.T) {
	ctx := t.Context()
	began := time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		name, machine, session string
		compacted              func(s *Service, machine, session string)
	}{
		{"Main, by its hook", "server", "conv1", func(s *Service, machine, session string) {
			s.Context(ctx, ContextParams{MachineID: machine, SessionID: session, RecoveryID: "c1", RecoveryOnly: true})
		}},
		{"a side conversation", "server", "side", func(s *Service, machine, session string) {
			if out := s.Context(ctx, ContextParams{MachineID: machine, SessionID: session, RecoveryID: "c1"}); out.RecoveryID != "c1" || out.Recovery != "" {
				t.Errorf("a conversation owed no records is not settled: %+v", out)
			}
		}},
		{"an Agent", "box", "agent", func(s *Service, machine, session string) {
			row := proto.Session{SessionID: session, Status: proto.StatusWorking, Compaction: &proto.Compaction{State: proto.CompactionRunning, StartedAt: began}}
			s.SessionsChanged(ctx, DeviceSessions{MachineID: machine, Sessions: []proto.Session{row}})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, _, todo := newSupervisedServiceOn(t, todoTestDB(t))
			notes := strings.Repeat("Keep the old path behind a flag. ", 40)
			if _, err := s.editTodo(ctx, todo.ID, managerstore.TodoEdit{Notes: &notes}); err != nil {
				t.Fatal(err)
			}
			read := func(args string) string {
				text, err := s.toolTodoGet(ctx, tc.machine, tc.session, json.RawMessage(`{"id":"`+todo.ID+`"`+args+`}`))
				if err != nil {
					t.Fatal(err)
				}
				return text
			}
			signal := func() bool {
				entries := []prompts.SuperviseEntry{{ID: todo.ID, Kind: "check_due"}}
				s.supervise.seenRules.Confirm(s.supervise.seenRules.Prepare(leaderRef(tc.machine, tc.session), entries))
				return entries[0].OmitRule
			}
			signal()
			read(`,"include_notes":true`)
			if !signal() || !strings.Contains(read(""), "unchanged since you read them") {
				t.Fatal("told again without a compaction")
			}
			tc.compacted(s, tc.machine, tc.session)
			if signal() {
				t.Error("its supervision rules count as known")
			}
			if strings.Contains(read(""), "unchanged since you read them") {
				t.Error("its notes count as read")
			}
		})
	}
}

// A compaction hook restores Main's records, but takes no receipt, so a changed rule goes with the next message, unless
// Main was the last to hold the files: then they are written again and say it themselves.
func TestAHooksCompactionEndsTheHoldOnTheRuleFiles(t *testing.T) {
	ctx := t.Context()
	s, f := ruleService(t, &memStore{})
	s.refreshInstructions(ctx)
	ruleMessage(s, "")
	ruleNotes(t, s, "I work on the mobile app.")
	ruleDelivered(s, ruleMessage(s, ""))
	s.refreshInstructions(ctx)
	if strings.Contains(ruleTexts(t, s, f), "mobile app") {
		t.Fatal("the files changed under a running conversation")
	}
	s.Context(ctx, ContextParams{SessionID: ruleMain, MachineID: "server", RecoveryID: "c1", RecoveryOnly: true})
	s.refreshInstructions(ctx)
	if !strings.Contains(ruleTexts(t, s, f), "mobile app") {
		t.Fatal("the compacted conversation lost the change and its files still say otherwise")
	}
}
