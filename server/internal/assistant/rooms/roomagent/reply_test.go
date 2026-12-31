package roomagent

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/rooms"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/transcript"

	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func finalText(items []proto.Item, id string) (reply, bool) {
	scan := replyScan{reply: reply{latest: true, awaiting: true}}
	found := scan.page(items, id)
	return scan.reply, found
}

func TestRoomAnswerBindsOneFinalTextToItsInput(t *testing.T) {
	t.Parallel()
	id := "room:room_x:line_000000000000000000000001"
	for _, cli := range []string{"codex", "agy", "claude"} {
		source := RoomSource("Example", id)
		input := proto.Item{Kind: proto.KindText, Role: "user", Source: source, Text: "call"}
		if cli == "agy" {
			input.Text = prompts.MessageSourceText(input.Text, source)
			input.ClientMsgID = "segment-once:" + id
			input.Source = nil
		}
		events := []proto.Item{
			input,
			{Role: "assistant", Kind: proto.KindText, Text: "private progress"},
			{Role: "assistant", Kind: proto.KindToolUse},
			{Role: "assistant", Kind: proto.KindText, Text: "@Kira internal progress", Narration: true},
			{Role: "assistant", Kind: proto.KindText, Text: "At noon."},
			{Role: "user", Kind: proto.KindText, Text: "private request"},
			{Role: "assistant", Kind: proto.KindText, Text: "private answer"},
		}
		if got, ok := finalText(events, id); !ok || got.text != "At noon." || got.latest {
			t.Errorf("%s: %+v %v", cli, got, ok)
		}
		if got, ok := finalText(events[:4], id); !ok || got.text != "" {
			t.Errorf("%s exposed a step: %+v %v", cli, got, ok)
		}
		if _, ok := finalText(events, "room:room_x:line_000000000000000000000002"); ok {
			t.Error("another turn was accepted")
		}
		events[0] = proto.Item{Role: "user", Kind: proto.KindText, Source: RoomSource("Example", "room:room_x:1-2")}
		if _, ok := finalText(events, id); ok {
			t.Error("admitted a legacy private answer")
		}
	}
}

type captureReply struct {
	Rooms
	sent []rooms.Say
}

func (c *captureReply) OfSession(context.Context, string) (rooms.Room, bool, error) {
	return rooms.Room{ID: "room_x", State: assistantwire.RoomStateOpen, Me: assistantwire.RoomPerson{Assistant: "Friday"}}, true, nil
}
func (c *captureReply) Send(_ context.Context, s rooms.Say) (rooms.Said, error) {
	if s.Text == "private" {
		return rooms.Said{}, rooms.Fail(assistantwire.CodeRoomLineSecret, errors.New("private path"))
	}
	c.sent = append(c.sent, s)
	return rooms.Said{}, nil
}

type replyConversation struct {
	Conversations
	row proto.Session
}

func (c replyConversation) Look(context.Context, string) (Seen, error) { return Seen{Row: &c.row}, nil }

func TestIdleBeforeRoomReplyDoesNotPublishFailure(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		row  proto.Session
	}{
		{"idle", proto.Session{Status: proto.StatusIdle}},
		{"previous interrupted turn", proto.Session{Status: proto.StatusIdle, TurnInterrupted: true}},
		{"previous interruption", proto.Session{Status: proto.StatusInterrupted}},
		{"previous stop", proto.Session{Status: proto.StatusIdle, TurnErrorKind: proto.TurnErrorStopped}},
		{"previous error", proto.Session{Status: proto.StatusIdle, TurnError: "failed"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			unlinked := roomNotice(proto.NoticeCodeRuntimeError)
			unlinked.Facets.Notice.Args = map[string]string{"reason": "transcript_unlinked"}
			checkRoomReplyAfterStaleInventory(t, tc.row, unlinked,
				roomNotice(proto.NoticeCodeUsageLimitWarning), roomNotice(proto.NoticeCodeUsageLimit),
				proto.Item{Role: "assistant", Kind: proto.KindText, Text: " "},
				proto.Item{Role: "assistant", Kind: proto.KindToolUse})
		})
	}
}

func TestRoomRetryAfterAPIErrorPublishesOnlyFinalAnswer(t *testing.T) {
	t.Parallel()
	checkRoomReplyAfterStaleInventory(t, proto.Session{Status: proto.StatusIdle},
		roomNotice(proto.NoticeCodeAPIError), roomNotice(proto.NoticeCodeRetrying))
}

func checkRoomReplyAfterStaleInventory(t *testing.T, row proto.Session, progress ...proto.Item) {
	t.Helper()
	const room, line = "room_x", "line_000000000000000000000001"
	id := rooms.DeliveryID(room, line, line)
	row.UpdatedAt = time.Unix(100, 0)
	items := []proto.Item{
		roomNotice(proto.NoticeCodeRuntimeError),
		{Role: "user", Kind: proto.KindText, Source: RoomSource("room", id), TS: row.UpdatedAt.Add(time.Second)},
	}
	captured := &captureReply{}
	d := New(Dependencies{
		Rooms:         func() Rooms { return captured },
		Conversations: replyConversation{row: row},
		Page: func(context.Context, string, int) ([]proto.Item, bool, error) {
			return items, false, nil
		},
		Outgoing: func(_ context.Context, _, _, text string) (string, error) { return text, nil },
	})
	if err := d.Finish(t.Context(), "session", room, line, line, false); !errors.Is(err, rooms.ErrIncomplete) || len(captured.sent) != 0 {
		t.Fatalf("input alone: sent=%v err=%v", captured.sent, err)
	}
	for i, item := range progress {
		item.TS = items[len(items)-1].TS.Add(time.Second)
		items = append(items, item)
		if err := d.Finish(t.Context(), "session", room, line, line, false); !errors.Is(err, rooms.ErrIncomplete) || len(captured.sent) != 0 {
			t.Fatalf("step %d (%s): sent=%v err=%v", i, item.Kind, captured.sent, err)
		}
	}
	items = append(items, proto.Item{Role: "assistant", Kind: proto.KindText, Text: "Ready.", TS: items[len(items)-1].TS.Add(time.Second)})
	if err := d.Finish(t.Context(), "session", room, line, line, false); err != nil || len(captured.sent) != 1 ||
		captured.sent[0].OnceID != id || captured.sent[0].Text != "Ready." {
		t.Fatalf("final reply: sent=%v err=%v", captured.sent, err)
	}
}

func roomNotice(code string) proto.Item {
	return proto.Item{Role: "system", Kind: proto.KindNotice, Facets: &proto.ItemFacets{Notice: &proto.NoticeFacet{Code: code}}}
}

func TestRoomRecoveryMatchesHistoryAndSettlesRefusals(t *testing.T) {
	t.Parallel()
	const line = "line_000000000000000000000001"
	const room = "room_x"
	id := rooms.DeliveryID(room, line, line)
	for _, tc := range []struct {
		name               string
		text, latestStatus string
		want               string
	}{
		{"older", "Public", proto.StatusInterrupted, "Public"},
		{"refused", "Do not send", proto.StatusIdle, ""},
		{"secret", "private", proto.StatusIdle, ""},
		{"oversize", strings.Repeat("a", assistantwire.RoomTextMax+1), proto.StatusIdle, "failure"},
		{"tool only", "", proto.StatusIdle, "failure"},
		{"stopped", "", proto.StatusIdle, ""},
		{"running", "", proto.StatusWorking, ""},
		{proto.NoticeCodeRuntimeError, "", proto.StatusOffline, "failure"},
		{proto.NoticeCodeAPIError, "", proto.StatusIdle, "failure"},
		{proto.NoticeCodeUsageLimit, "", proto.StatusIdle, "failure"},
		{proto.NoticeCodeInterrupted, "", proto.StatusIdle, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			captured := &captureReply{}
			calls := 0
			rebound := ""
			closed := false
			d := New(Dependencies{Rooms: func() Rooms { return captured },
				Conversations: replyConversation{row: proto.Session{Status: tc.latestStatus}},
				Rebind:        func(session, got string) { rebound = got },
				Page: func(_ context.Context, session string, before int) ([]proto.Item, bool, error) {
					if before == 0 && tc.name == "older" {
						return []proto.Item{{Seq: 9, Kind: proto.KindText, Role: "user", Text: "private question"}, {Seq: 10, Kind: proto.KindText, Role: "assistant", Text: "private answer"}}, true, nil
					}
					if tc.name == "older" && before != 9 {
						t.Fatal(before)
					}
					answer := proto.Item{Role: "assistant", Kind: proto.KindText, Text: tc.text}
					switch tc.name {
					case "tool only":
						answer.Kind = proto.KindToolUse
					case "stopped":
						answer.Kind, answer.Text = proto.KindNotice, transcript.InterruptedNotice
					case proto.NoticeCodeRuntimeError, proto.NoticeCodeAPIError, proto.NoticeCodeUsageLimit, proto.NoticeCodeInterrupted:
						answer = roomNotice(tc.name)
					}
					items := []proto.Item{{Seq: 1, Kind: proto.KindText, Role: "user", Text: "called", Source: RoomSource("room", id)}, answer}
					if closed {
						items = append(items, proto.Item{Role: "system", Kind: proto.KindTurnDuration})
					}
					return items, false, nil
				},
				Outgoing: func(_ context.Context, session, room, text string) (string, error) {
					calls++
					if tc.name == "refused" {
						return "", errors.New("denied")
					}
					return text, nil
				}})
			switch tc.name {
			case "tool only", proto.NoticeCodeAPIError, proto.NoticeCodeUsageLimit:
				if err := d.Finish(t.Context(), "session", room, line, line, false); !errors.Is(err, rooms.ErrIncomplete) || calls != 0 {
					t.Fatalf("before completion: outgoing=%d err=%v", calls, err)
				}
				closed = true
			}
			err := d.Finish(t.Context(), "session", room, line, line, false)
			if tc.name == "running" {
				if !errors.Is(err, rooms.ErrBusy) || rebound != id {
					t.Fatal("unbound recovery", err, rebound)
				}
				return
			}
			if err != nil || calls > 1 {
				t.Fatal(err, calls)
			}
			if tc.want == "" {
				if len(captured.sent) > 0 {
					t.Fatal("posted refused or stopped text")
				}
				return
			}
			if len(captured.sent) != 1 {
				t.Fatal("missing answer")
			}
			got := captured.sent[0]
			if got.Answers != line || got.Text == "" || tc.want == "failure" && !strings.Contains(got.Text, "Friday") || tc.want != "failure" && got.Text != tc.want {
				t.Fatalf("unexpected reply %.100q", got.Text)
			}
		})
	}
}

func TestRoomSilentReplyFollowsOnlyItsOwnBackgroundCommand(t *testing.T) {
	t.Parallel()
	const room, line = "room_x", "line_x"
	id := rooms.DeliveryID(room, line, line)
	input := proto.Item{Role: "user", Kind: proto.KindText, Source: RoomSource("chat", id)}
	start := func(id string) proto.Item {
		return proto.Item{Role: "assistant", Kind: proto.KindToolUse, Facets: &proto.ItemFacets{
			Task: &proto.TaskFacet{ID: id, Kind: proto.TaskKindShell, Status: proto.TaskStatusRunning}}}
	}
	launch, second, daemon := start("job"), start("second"), start("server")
	daemon.Facets.Task.BackgroundKind = proto.BackgroundTaskKindDaemon
	wake := func(id string) proto.Item {
		return proto.Item{Role: "system", Kind: proto.KindNotice, Wake: true, Facets: &proto.ItemFacets{
			Task: &proto.TaskFacet{ID: id, Kind: proto.TaskKindShell, Status: proto.TaskStatusCompleted}}}
	}
	end := func(status string) proto.Item {
		item := wake("job")
		item.Wake, item.Facets.Task.Status = false, status
		return item
	}
	ended, failed, cancelled := end(proto.TaskStatusCompleted), end(proto.TaskStatusFailed), end(proto.TaskStatusCancelled)
	unowned := proto.Item{Role: "system", Kind: proto.KindNotice, Wake: true}
	restart := roomNotice(proto.NoticeCodeServerRestart)
	silent := proto.Item{Role: "assistant", Kind: proto.KindText, Text: prompts.RoomSilent}
	answer := proto.Item{Role: "assistant", Kind: proto.KindText, Text: "Ready"}
	other := proto.Item{Role: "assistant", Kind: proto.KindText, Text: "Unrelated"}
	for _, tc := range []struct {
		name  string
		items []proto.Item
		wait  bool
		want  string
	}{
		{"running", []proto.Item{input, launch, silent}, true, ""},
		{"completed without wake", []proto.Item{input, launch, silent, ended}, false, ""},
		{"failed without wake", []proto.Item{input, launch, silent, failed}, false, ""},
		{"one still running", []proto.Item{input, launch, second, silent, ended}, true, ""},
		{"restart cancels all", []proto.Item{input, launch, second, silent, restart}, false, ""},
		{"restart before new command", []proto.Item{input, launch, restart, second, silent}, true, ""},
		{"wake after restart", []proto.Item{input, launch, silent, restart, wake("job"), other}, false, ""},
		{"restart during private wake", []proto.Item{input, launch, silent, wake("other"), other, restart}, false, ""},
		{"other wake", []proto.Item{input, launch, silent, wake("other"), other}, true, ""},
		{"cancelled after other wake", []proto.Item{input, launch, silent, wake("other"), other, cancelled}, false, ""},
		{"completed after other wake", []proto.Item{input, launch, silent, wake("other"), other, ended}, false, ""},
		{"failed after other wake", []proto.Item{input, launch, silent, wake("other"), other, failed}, false, ""},
		{"foreign first", []proto.Item{input, launch, silent, wake("other"), wake("job"), other}, false, ""},
		{"foreign last", []proto.Item{input, launch, silent, wake("job"), wake("other"), other}, false, ""},
		{"unknown in batch", []proto.Item{input, launch, silent, unowned, roomNotice(proto.NoticeCodeRetrying), wake("job"), other}, false, ""},
		{"mixed launches private work", []proto.Item{input, launch, silent, wake("other"), wake("job"), second, silent, wake("second"), other}, false, ""},
		{"both owned", []proto.Item{input, launch, second, silent, wake("second"), wake("job"), answer}, false, answer.Text},
		{"own after other", []proto.Item{input, launch, silent, wake("other"), other, wake("job"), answer}, false, answer.Text},
		{"own wake", []proto.Item{input, launch, silent, wake("job"), answer}, false, answer.Text},
		{"cancelled", []proto.Item{input, launch, silent, cancelled}, false, ""},
		{"interrupted", []proto.Item{input, launch, silent, roomNotice(proto.NoticeCodeInterrupted), wake("job"), other}, false, ""},
		{"silent again", []proto.Item{input, launch, silent, wake("job"), silent}, false, ""},
		{"private input", []proto.Item{input, launch, silent, {Role: "user", Kind: proto.KindText}, wake("job"), other}, false, ""},
		{"explicit answer", []proto.Item{input, launch, answer}, false, answer.Text},
		{"daemon", []proto.Item{input, daemon, silent}, false, ""},
		{"already done", []proto.Item{input, launch, ended, silent}, false, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			captured := &captureReply{}
			d := New(Dependencies{
				Rooms:         func() Rooms { return captured },
				Conversations: replyConversation{row: proto.Session{Status: proto.StatusIdle}},
				Page: func(_ context.Context, _ string, before int) ([]proto.Item, bool, error) {
					if before == 0 {
						before = len(tc.items) + 1
					}
					item := tc.items[before-2]
					item.Seq = before - 1
					return []proto.Item{item}, item.Seq > 1, nil
				},
				Outgoing: func(_ context.Context, _, _, text string) (string, error) { return text, nil },
			})
			err := d.Finish(t.Context(), "session", room, line, line, false)
			var wantErr error
			if tc.wait {
				wantErr = rooms.ErrIncomplete
			}
			if !errors.Is(err, wantErr) {
				t.Errorf("finish=%v, want %v", err, wantErr)
			}
			if tc.want == "" && len(captured.sent) != 0 || tc.want != "" && (len(captured.sent) != 1 || captured.sent[0].Text != tc.want) {
				t.Errorf("got posts=%v, want %q", captured.sent, tc.want)
			}
		})
	}
}

func TestRoomCommandCompletionRequiresStableIdleTranscript(t *testing.T) {
	t.Parallel()
	const room, line = "room_x", "line_x"
	id := rooms.DeliveryID(room, line, line)
	for _, tc := range []struct {
		name    string
		foreign bool
		after   proto.Session
		want    error
	}{
		{"planner starts during read", false, proto.Session{Status: proto.StatusWorking, Rev: 2}, rooms.ErrBusy},
		{"planner finishes during read", false, proto.Session{Status: proto.StatusIdle, Rev: 2}, rooms.ErrIncomplete},
		{"working after private wake", true, proto.Session{Status: proto.StatusWorking, Rev: 1}, rooms.ErrBusy},
	} {
		t.Run(tc.name, func(t *testing.T) {
			conversation := &replyConversation{row: proto.Session{Status: proto.StatusIdle, Rev: 1}}
			items := []proto.Item{
				{Role: "user", Kind: proto.KindText, Source: RoomSource("chat", id)},
				{Role: "user", Kind: proto.KindToolResult, Facets: &proto.ItemFacets{
					Task: &proto.TaskFacet{ID: "job", Kind: proto.TaskKindShell, Status: proto.TaskStatusRunning}}},
				{Role: "assistant", Kind: proto.KindText, Text: prompts.RoomSilent},
			}
			if tc.foreign {
				conversation.row = tc.after
				items = append(items, proto.Item{Role: "system", Kind: proto.KindNotice, Wake: true},
					proto.Item{Role: "assistant", Kind: proto.KindText, Text: "Private result"})
			}
			items = append(items, proto.Item{Role: "system", Kind: proto.KindNotice, Facets: &proto.ItemFacets{
				Task: &proto.TaskFacet{ID: "job", Kind: proto.TaskKindShell, Status: proto.TaskStatusCompleted}}})
			captured := &captureReply{}
			after := tc.after
			d := New(Dependencies{
				Rooms: func() Rooms { return captured }, Conversations: conversation,
				Page: func(context.Context, string, int) ([]proto.Item, bool, error) {
					conversation.row = after
					return items, false, nil
				},
				Rebind:   func(string, string) { t.Fatal("bound a private or superseded turn") },
				Outgoing: func(_ context.Context, _, _, text string) (string, error) { return text, nil },
			})
			finish := func() error { return d.Finish(t.Context(), "session", room, line, line, false) }
			if err := finish(); !errors.Is(err, tc.want) || len(captured.sent) != 0 {
				t.Fatalf("unmarked completion: posts=%v err=%v, want %v", captured.sent, err, tc.want)
			}

			// The planner response marks the same notice as a wake.
			items[len(items)-1].Wake = true
			items = append(items, proto.Item{Role: "assistant", Kind: proto.KindText, Text: "Ready"})
			after = proto.Session{Status: proto.StatusIdle, Rev: 3}
			conversation.row = after
			if err := finish(); err != nil || len(captured.sent) != 1 || captured.sent[0].Text != "Ready" || captured.sent[0].OnceID != id {
				t.Fatalf("settled reply: posts=%v err=%v", captured.sent, err)
			}
		})
	}
}

func TestRoomReplyFollowsInputAcrossPages(t *testing.T) {
	t.Parallel()
	const id = "room:room_x:line_x"
	input := proto.Item{Seq: 1, Role: "user", Kind: proto.KindText, Source: RoomSource("chat", id)}
	items := []proto.Item{
		input,
		{Seq: 2, Role: "assistant", Kind: proto.KindText, Text: "intermediate"},
		{Seq: 3, Role: "assistant", Kind: proto.KindToolUse},
		{Seq: 4, Role: "assistant", Kind: proto.KindText, Text: "answer"},
		{Seq: 5, Role: "system", Kind: proto.KindTurnDuration},
		{Seq: 6, Role: "user", Kind: proto.KindText, Text: "private"},
		{Seq: 7, Role: "assistant", Kind: proto.KindText, Text: "private answer"},
	}
	for _, end := range []int{3, 5, 7} {
		want, _ := finalText(items[:end], id)
		for size := 1; size <= end; size++ {
			d := New(Dependencies{Page: func(_ context.Context, _ string, before int) ([]proto.Item, bool, error) {
				n := end
				if before != 0 {
					n = before - 1
				}
				start := max(n-size, 0)
				return items[start:n], start != 0, nil
			}})
			got, err := d.readReply(t.Context(), "session", id)
			if err != nil || got != want {
				t.Errorf("end=%d page=%d got=%+v err=%v want=%+v", end, size, got, err, want)
			}
		}
	}
}

type missingSession struct {
	Conversations
	gone bool
}

func (m missingSession) Look(context.Context, string) (Seen, error) { return Seen{Gone: m.gone}, nil }

func TestRoomPublicationSurvivesMissingSession(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		posted, gone bool
		replies      int
		retry        bool
	}{
		{true, false, 0, false}, {true, true, 0, false}, {false, true, 1, false}, {false, false, 0, true},
	} {
		captured := &captureReply{}
		d := New(Dependencies{Rooms: func() Rooms { return captured }, Conversations: missingSession{gone: tc.gone},
			Outgoing: func(_ context.Context, _, _, text string) (string, error) { return text, nil },
		})
		err := d.Finish(t.Context(), "session", "room_x", "line_x", "line_x", tc.posted)
		if (err != nil) != tc.retry || len(captured.sent) != tc.replies {
			t.Errorf("posted=%t gone=%t err=%v replies=%v", tc.posted, tc.gone, err, captured.sent)
		}
	}
}
