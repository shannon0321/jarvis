package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/inbox/channels"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/channel"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func TestResolutionText(t *testing.T) {
	yes, no := true, false
	q := proto.Interaction{Kind: proto.IxQuestion, Questions: []proto.Question{{Question: "a"}, {Question: "b"}}}
	for _, c := range []struct {
		ix   proto.Interaction
		r    proto.Resolution
		want string
	}{
		{q, proto.Resolution{Answers: map[string]string{"a": "1", "b": "2"}}, "已回答：1；2"},
		{proto.Interaction{Kind: proto.IxPlan}, proto.Resolution{Approve: &yes, Mode: "acceptEdits"}, "已批准，自动接受编辑"},
		{proto.Interaction{Kind: proto.IxPlan}, proto.Resolution{Approve: &no, Feedback: "拆小点"}, "已打回：拆小点"},
		{proto.Interaction{Kind: proto.IxPermission}, proto.Resolution{Allow: &yes, Always: true}, "已允许（本会话不再问）"},
		{proto.Interaction{Kind: proto.IxPermission}, proto.Resolution{Allow: &no}, "已拒绝"},
		{proto.Interaction{}, proto.Resolution{Dismiss: true}, "已忽略"},
	} {
		if got := resolutionText("", c.ix, c.r); got != c.want {
			t.Errorf("%+v: %q, want %q", c.r, got, c.want)
		}
	}
	if got := resolutionText(i18n.En, proto.Interaction{}, proto.Resolution{Approve: &yes, Mode: "acceptEdits"}); got != "Approved, auto-accepting edits" {
		t.Fatal(got)
	}
	if got := resolutionText("", proto.Interaction{}, proto.Resolution{Approve: &yes}); got != "已批准" {
		t.Fatal(got)
	}
}

func TestStripContext(t *testing.T) {
	for in, want := range map[string]string{
		"<persona-context kind=\"context\" title=\"x\" url=\"\">\n快照\n</persona-context>\n真正的问题":            "真正的问题",
		"<persona-context>\n快照\n</persona-context>\n<persona-context kind=\"doc\">文档</persona-context>\n问题": "问题",
		"问题\n<persona-context kind=\"context\">\n被截断":                                                       "问题",
	} {
		if got := stripContext(in); got != want {
			t.Fatalf("strip %q = %q, want %q", in, got, want)
		}
	}
}

// The snapshot says which channels each conversation's messages came from (newest first) and where a channel's turn is
// followed or was just answered: the hub draws the first and leaves the finished push out for the second.
func TestChannelsReportMarksAndTurns(t *testing.T) {
	s := newTestService(t, newFakeHub().withMachine())
	now := time.Date(2026, 11, 4, 10, 0, 0, 0, time.UTC)
	s.chans.now = func() time.Time { return now }
	s.noteChannelConversation("wechat", "server", "c1")
	time.Sleep(2 * time.Millisecond)
	s.noteChannelConversation("examplechat", "server", "c1")
	s.chans.mu.Lock()
	s.loadChannelStateLocked(context.Background())
	s.chans.st.Runs = append(s.chans.st.Runs, &channel.Run{ID: "r1", Channel: "wechat", MachineID: "server", SessionID: "c2"})
	s.chans.answered = map[[2]string]time.Time{{"server", "c3"}: now.Add(-time.Minute), {"server", "old"}: now.Add(-2 * time.Hour)}
	s.chans.mu.Unlock()
	r := s.channelsReport()
	if r == nil || len(r.Marks) != 1 || r.Marks[0].SessionID != "c1" || len(r.Marks[0].Channels) != 2 || r.Marks[0].Channels[0] != "examplechat" {
		t.Fatalf("marks %+v", r)
	}
	if len(r.Turns) != 2 || r.Turns[0].SessionID != "c2" || !r.Turns[0].Answered.IsZero() || r.Turns[1].SessionID != "c3" || r.Turns[1].Answered.IsZero() {
		t.Fatalf("turns %+v", r.Turns)
	}
}

// Legacy settings and channel state entries from the removed built-in Feishu bot must load silently without error,
// pruning retired feishu runs/asks while preserving active plugin channel state.
func TestLegacyFeishuStateAndRunsAreIgnoredOnLoad(t *testing.T) {
	st := &memStore{}
	ctx := context.Background()
	_ = st.PutSetting(ctx, "bots.feishu.state", map[string]any{
		"current": map[string]any{"kind": "main"},
		"seen":    []string{"om_1"},
		"pairing": "ou_legacy@100",
		"cards":   map[string]any{"ix_old": map[string]any{"message_id": "om_card"}},
	})
	_ = st.PutSetting(ctx, "bots.feishu", map[string]any{
		"enabled":    true,
		"app_id":     "cli_legacy",
		"app_secret": "secret_legacy",
	})
	_ = st.PutSetting(ctx, channelsStateKey, channelsState{
		Runs: []*channel.Run{
			{ID: "fb_legacy", Channel: "feishu", MachineID: "server", SessionID: "c_legacy"},
			{ID: "ex_active", Channel: "examplechat", MachineID: "server", SessionID: "c_active"},
		},
		Asks: []*channel.Ask{
			{ID: "ix_legacy", Channel: "feishu", MachineID: "server", SessionID: "c_legacy"},
			{ID: "ix_active", Channel: "examplechat", MachineID: "server", SessionID: "c_active"},
		},
	})
	s := newServiceOn(t, newFakeHub().withMachine(), st)
	if runs := s.channelRuns("feishu"); len(runs) != 0 {
		t.Fatalf("legacy feishu runs were not pruned: %+v", runs)
	}
	if runs := s.channelRuns("examplechat"); len(runs) != 1 || runs[0].ID != "ex_active" {
		t.Fatalf("active plugin channel run lost: %+v", runs)
	}
	s.chans.mu.Lock()
	asks := slices.Clone(s.chans.st.Asks)
	s.chans.mu.Unlock()
	if len(asks) != 1 || asks[0].ID != "ix_active" {
		t.Fatalf("channel asks after pruning = %+v", asks)
	}
}

// A channel with nowhere to send to yet (the hub's cannot_send) is told apart from a failed send; an answer is cut to
// what the channel's messages hold.
func TestChannelSendSplitsAndKnowsCannotSend(t *testing.T) {
	f := newFakeHub().withMachine()
	f.answerApp(AppChannels, ChannelsList, func(json.RawMessage) (any, error) {
		return map[string]any{"channels": []channel.View{{ID: "examplechat", Name: "Example Chat", Kind: channel.KindIM, Source: channel.SourcePlugin,
			Installed: true, State: channel.StateConnected, Capabilities: channel.Capabilities{MaxText: 200}}}}, nil
	})
	refused := false
	var sent []map[string]any
	f.answerApp(AppChannels, ChannelsSend, func(p json.RawMessage) (any, error) {
		if refused {
			return nil, &rpc.Error{Code: CodeCannotSend, Message: "nowhere yet"}
		}
		var m map[string]any
		_ = json.Unmarshal(p, &m)
		sent = append(sent, m)
		return map[string]any{}, nil
	})
	s := newTestService(t, f)
	ctx := context.Background()
	long := ""
	for len([]rune(long)) < 500 {
		long += "会议安排在上午十点。"
	}
	if err := s.channelSend(ctx, "examplechat", "ref", long, channel.OutAnswer, "m1"); err != nil {
		t.Fatal(err)
	}
	if len(sent) < 3 || sent[0]["ref"] != "ref#0" || sent[0]["reply_to"] != "m1" || len([]rune(sent[0]["text"].(string))) > 200 {
		t.Fatalf("sent %v", sent)
	}
	refused = true
	if err := s.channelSend(ctx, "examplechat", "ref2", "短", channel.OutAsk, ""); !errors.Is(err, channels.ErrCannotSend) {
		t.Fatalf("cannot_send: %v", err)
	}
}

// A run keeps its answer until the hub takes it: the hub not answering where the channel is, or the send failing, is
// tried again with the same ref.
func TestChannelAnswerWaitsForTheHub(t *testing.T) {
	f := newFakeHub().withMachine()
	down := true
	f.answerApp(AppChannels, ChannelsList, func(json.RawMessage) (any, error) {
		if down {
			return nil, errors.New("the hub is restarting")
		}
		return map[string]any{"channels": []channel.View{{ID: "examplechat", Name: "Example Chat", Kind: channel.KindIM, Source: channel.SourcePlugin,
			Installed: true, State: channel.StateConnected}}}, nil
	})
	var sent []map[string]any
	f.answerApp(AppChannels, ChannelsSend, func(p json.RawMessage) (any, error) {
		var m map[string]any
		_ = json.Unmarshal(p, &m)
		sent = append(sent, m)
		return map[string]any{}, nil
	})
	s := newTestService(t, f)
	r := &channel.Run{ID: "examplechat_m1", Channel: "examplechat", MachineID: "server", SessionID: "c1", ReplyTo: "m1", Base: 3, Started: time.Now()}
	prog := &chanLive{mu: newChanMutex(), checking: newChanMutex(), done: make(chan struct{})}
	s.chans.mu.Lock()
	s.loadChannelStateLocked(context.Background())
	s.chans.st.Runs = append(s.chans.st.Runs, r)
	s.chans.live = map[string]*chanLive{r.ID: prog}
	s.chans.mu.Unlock()
	s.finishChannelRun(r, &channel.Result{Answer: "答案"})
	if n := len(s.channelRuns("examplechat")); n != 1 || len(sent) != 0 {
		t.Fatalf("with the hub away: %d runs, sent %v", n, sent)
	}
	f.mu.Lock()
	down = false
	f.mu.Unlock()
	s.forgetChannelList()
	s.finishChannelRun(r, &channel.Result{Answer: "答案"})
	if n := len(s.channelRuns("examplechat")); n != 0 || len(sent) != 1 || sent[0]["ref"] != "examplechat_m1:3" || sent[0]["text"] != "答案" {
		t.Fatalf("back: %d runs, sent %v", n, sent)
	}
}

// The text a followed conversation writes comes many times a second: one per conversation waits in line, with the
// newest text, and the important events are never crowded out.
func TestBusDeltasAreTakenTogether(t *testing.T) {
	b := NewBusHub(BusOptions{Logf: testLogf(t)})
	delta := func(sid, text string) json.RawMessage {
		raw, _ := json.Marshal(SessionDelta{MachineID: "server", SessionID: sid, Text: text})
		return raw
	}
	for i := 0; i < 5000; i++ {
		b.queueEvent(assistantwire.EventSessionDelta, delta("c1", fmt.Sprint("第", i, "个字")))
	}
	b.queueEvent(assistantwire.EventSessionDelta, delta("c2", "另一段"))
	b.queueEvent(assistantwire.EventTurnEnded, json.RawMessage(`{"machine_id":"server","session_id":"c1"}`))
	if n := len(b.events); n != 3 {
		t.Fatalf("%d events waiting, want 3", n)
	}
	first := <-b.events
	var p SessionDelta
	_ = json.Unmarshal(b.takeDelta(first.params), &p)
	if p.SessionID != "c1" || p.Text != "第4999个字" {
		t.Fatalf("delta %+v", p)
	}
}

// waitUntil waits up to 5 seconds for ok.
func waitUntil(t *testing.T, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal("timed out")
}

// pagedHub answers session.items a page at a time after the seq asked (more_after while more follow) and session.item
// whole: the transcript a run's answer is read from over the bus.
type pagedHub struct {
	*fakeHub
	items []proto.Item
	page  int
	full  map[string]string
	after []int // the after_seq of each session.items asked
}

func (h *pagedHub) DeviceCall(ctx context.Context, p assistantwire.DeviceCall) (json.RawMessage, error) {
	var a struct {
		SessionID string `json:"session_id"`
		After     int    `json:"after_seq"`
		ItemID    string `json:"item_id"`
		Lazy      bool   `json:"lazy_images"`
	}
	_ = json.Unmarshal(p.Params, &a)
	switch {
	case p.Method == DeviceSessionItems && a.SessionID == "s1" && a.Lazy:
		h.after = append(h.after, a.After)
		var page []proto.Item
		for _, it := range h.items {
			if it.Seq > a.After && len(page) < h.page {
				page = append(page, it)
			}
		}
		to := a.After
		if len(page) > 0 {
			to = page[len(page)-1].Seq
		}
		return json.Marshal(map[string]any{"items": page, "more_after": to < h.items[len(h.items)-1].Seq, "to_seq": to})
	case p.Method == "session.item" && a.SessionID == "s1":
		return json.Marshal(proto.Item{ID: a.ItemID, Role: "assistant", Kind: proto.KindText, Text: h.full[a.ItemID]})
	}
	return h.fakeHub.DeviceCall(ctx, p)
}

// The assistant reads a run's answer over the bus (channel.ReadTurn): every page after the run's base, its message
// found, the answer's cut item read whole.
func TestReadTurnOverTheBus(t *testing.T) {
	f := newFakeHub().withMachine()
	h := &pagedHub{fakeHub: f, page: 2, full: map[string]string{"a4": "the whole answer"}, items: []proto.Item{
		{ID: "u1", Seq: 1, Role: "user", Kind: proto.KindText, Text: "earlier"},
		{ID: "u2", Seq: 2, Role: "user", Kind: proto.KindText, Text: "ours", ClientMsgID: "wechat-1"},
		{ID: "t3", Seq: 3, Role: "assistant", Kind: proto.KindToolUse},
		{ID: "a4", Seq: 4, Role: "assistant", Kind: proto.KindText, Text: "the whole…", FullSize: 16},
	}}
	s := withSettings(t, f, New(Options{Hub: h, Store: func() Store { return &memStore{} }, Logf: testLogf(t)}))
	rd, err := s.readTurn(context.Background(), &channel.Run{MachineID: "server", SessionID: "s1", MsgIDs: []string{"wechat-1"}})
	if err != nil || !rd.Found || rd.Answer != "the whole answer" || rd.Last != 4 {
		t.Fatalf("%+v %v", rd, err)
	}
	if !slices.Equal(h.after, []int{0, 2}) {
		t.Fatalf("pages asked after %v", h.after)
	}
}

// A turn that ended without words says why, when the conversation says; otherwise the plain line as before.
func TestEmptyAnswerSaysWhyItStopped(t *testing.T) {
	if got := emptyAnswer("zh-Hans", "API 错误：overloaded"); got != "这一轮没有文字回答就停了：API 错误：overloaded" {
		t.Fatalf("with a reason: %q", got)
	}
	if got := emptyAnswer("zh-Hans", " "); got != "（这一轮没有文字回答）" {
		t.Fatalf("without: %q", got)
	}
	if got := emptyAnswer("en", "已中断"); !strings.Contains(got, "stopped without a text answer: 已中断") {
		t.Fatalf("en: %q", got)
	}
}

// A message that comes while the previous run's answer waits for a progress update to let go of it is not folded
// into that run: the answer goes out under the earlier message, and the later message's answer would carry it again.
func TestChannelRunBeingAnsweredIsNotFolded(t *testing.T) {
	s, _, sent := channelServiceForKind(t, channel.KindIM)
	r := &channel.Run{ID: "ex_m1", Channel: "examplechat", MachineID: "server", SessionID: "c1", ReplyTo: "om_m1", Label: "Persona",
		Started: time.Now(), MsgIDs: []string{"examplechat-m1"}}
	s.startChannelRun(r)
	waitUntil(t, func() bool { _, live := s.channelRunByID(r.ID); return live != nil })
	_, prog := s.channelRunByID(r.ID)
	prog.mu.Lock()
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		s.finishChannelRun(r, &channel.Result{Answer: "答一"})
	}()
	time.Sleep(50 * time.Millisecond)
	next := &channel.Run{ID: "ex_m2", Channel: "examplechat", MachineID: "server", SessionID: "c1", ReplyTo: "om_m2", Label: "Persona",
		Started: time.Now(), MsgIDs: []string{"examplechat-m2"}}
	started := make(chan struct{})
	go func() {
		defer close(started)
		s.startChannelRun(next)
	}()
	time.Sleep(50 * time.Millisecond)
	prog.mu.Unlock()
	for _, ch := range []chan struct{}{finished, started} {
		select {
		case <-ch:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out")
		}
	}
	s.chans.mu.Lock()
	folded, ids := len(next.Folded), slices.Clone(next.MsgIDs)
	s.chans.mu.Unlock()
	if folded != 0 || len(ids) != 1 {
		t.Fatalf("the next run took in the one being answered: %d folded, msg ids %v", folded, ids)
	}
	if len(*sent) != 1 || (*sent)[0]["text"] != "答一" || (*sent)[0]["reply_to"] != "om_m1" {
		t.Fatalf("sent %v", *sent)
	}
}

// A channel's first message to a new conversation goes in without a client message id. A second one sent before it is
// answered is folded in by startChannelRun; the one answer still holds the first message's answer (#4746).
func TestNewConversationsFirstMessageFoldedIsAnswered(t *testing.T) {
	f := newFakeHub().withMachine()
	h := &pagedHub{fakeHub: f, page: 3, items: []proto.Item{
		{ID: "u1", Seq: 1, Role: "user", Kind: proto.KindText, Text: "first"},
		{ID: "t2", Seq: 2, Role: "assistant", Kind: proto.KindToolUse, ToolName: "Bash"},
		{ID: "a3", Seq: 3, Role: "assistant", Kind: proto.KindText, Text: "first answer"},
		{ID: "u4", Seq: 4, Role: "user", Kind: proto.KindText, Text: "second", ClientMsgID: "examplechat-om2"},
		{ID: "a5", Seq: 5, Role: "assistant", Kind: proto.KindText, Text: "second answer"},
		{ID: "d6", Seq: 6, Role: "system", Kind: proto.KindTurnDuration, TurnDuration: &proto.TurnDuration{DurationMS: 5}},
	}}
	s := withSettings(t, f, New(Options{Hub: h, Store: func() Store { return &memStore{} }, Logf: testLogf(t)}))
	s.startChannelRun(&channel.Run{ID: "ex_om1", Channel: "examplechat", ReplyTo: "om1", MachineID: "server", SessionID: "s1",
		TargetKind: targetPersona, Started: time.Now().UTC(), Ext: map[string]string{}})
	s.startChannelRun(&channel.Run{ID: "ex_om2", Channel: "examplechat", ReplyTo: "om2", MachineID: "server", SessionID: "s1",
		TargetKind: targetPersona, Base: 3, MsgIDs: []string{"examplechat-om2"}, Probe: "second", Started: time.Now().UTC(),
		Ext: map[string]string{}})
	runs := s.channelRuns("examplechat")
	if len(runs) != 1 || runs[0].ID != "ex_om2" || len(runs[0].Folded) != 1 {
		t.Fatalf("runs %+v", runs)
	}
	rd, err := s.readTurn(context.Background(), &runs[0])
	if err != nil || !rd.Found || rd.Answer != "first answer\n\nsecond answer" {
		t.Fatalf("%+v %v", rd, err)
	}
}
