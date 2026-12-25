package assistant

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// spaceHub is a fake hub with one machine: the main conversation and another of the assistant's own, and two of the
// health space's.
func spaceHub() *fakeHub {
	f := rulesHub(Device{ID: "server", Name: "服务器", Kind: "local", Home: "/home/me"})
	f.sessions["server"] = []proto.Session{
		{SessionID: "main-0000-0000", Cwd: "/home/me/.persona/assistant", Assistant: true, Title: "Persona", LastText: "今天的会"},
		{SessionID: "work-0000-0000", Cwd: "/home/me/.persona/assistant", Assistant: true, Title: "1105 | 研究 | 工作的事", LastText: "工作"},
		{SessionID: "sleep-000-0000", Cwd: "/home/me/.persona/tracks/qa-private", Assistant: true, Space: testSpace, Title: "睡眠", LastText: "睡了 6 小时"},
		{SessionID: "steps-000-0000", Cwd: "/home/me/.persona/tracks/qa-private", Assistant: true, Title: "步数", LastText: "8000 步"}, // Space from its directory
	}
	return f
}

func spaceTool(t *testing.T, s *Service, self, name, args string) (string, bool) {
	t.Helper()
	res := s.Tool(context.Background(), ToolCall{MachineID: "server", SessionID: self, Name: name, Arguments: json.RawMessage(args)})
	b, _ := json.Marshal(res)
	return string(b), res.IsError
}

// Each space lists only its own conversations, in the app's list and to the conversation tools.
func TestSpaceIsolation(t *testing.T) {
	ctx := context.Background()
	f := spaceHub()
	s := newTestService(t, f)
	setSettings(t, s, func(v *Settings) { v.MachineID, v.Main = "server", "main-0000-0000" })

	ids := func(v assistantView) []string {
		var out []string
		for _, c := range v.Conversations {
			out = append(out, c.SessionID)
		}
		return out
	}
	if got := strings.Join(ids(s.view(ctx, false)), ","); got != "main-0000-0000,work-0000-0000" {
		t.Fatalf("assistant's list: %s", got)
	}
	v := s.view(ctx, false, testSpace)
	if got := strings.Join(ids(v), ","); got != "sleep-000-0000,steps-000-0000" {
		t.Fatalf("health list: %s", got)
	}
	if v.Cwd != "/home/me/.persona/tracks/qa-private" {
		t.Fatalf("health cwd %q", v.Cwd)
	}

	// From the main conversation: the health ones are not there.
	out, _ := spaceTool(t, s, "main-0000-0000", "agents_list", `{"kind":"conversations"}`)
	if strings.Contains(out, "sleep") || strings.Contains(out, "steps") || !strings.Contains(out, "work-0000-0000") {
		t.Fatalf("main's conversation list: %s", out)
	}
	if out, isErr := spaceTool(t, s, "main-0000-0000", "agent_read", `{"conversation":"sleep-000-0000"}`); !isErr {
		t.Fatalf("main read a health conversation: %s", out)
	}
	if _, isErr := spaceTool(t, s, "main-0000-0000", "agent_send", `{"session_id":"steps-000-0000","text":"hi"}`); !isErr {
		t.Fatal("main sent to a health conversation")
	}
	// From the health space: only its own.
	out, _ = spaceTool(t, s, "sleep-000-0000", "agents_list", `{"kind":"conversations"}`)
	if strings.Contains(out, "main-0000") || strings.Contains(out, "work-0000") || !strings.Contains(out, "steps-000-0000") {
		t.Fatalf("health's conversation list: %s", out)
	}
	if _, isErr := spaceTool(t, s, "sleep-000-0000", "agent_read", `{"conversation":"work-0000-0000"}`); !isErr {
		t.Fatal("health read the assistant's conversation")
	}
}

// A conversation of a track starts in the track's directory; the main conversation can't be one, and an unknown space
// is refused.
func TestSpaceStart(t *testing.T) {
	ctx := context.Background()
	s, f := spaceTrackService(t)
	s.devs = spaceDevs{fleetDevs: newFleetDevs()}
	sess, err := s.Start(ctx, StartParams{Text: "这周睡得怎么样", Space: "qa-plain"})
	if err != nil {
		t.Fatal(err)
	}
	if sess.Space != "qa-plain" {
		t.Fatalf("space %q", sess.Space)
	}
	p := f.prepared[len(f.prepared)-1]
	if p["dir"] != compat.StateDir+"/tracks/qa-plain" {
		t.Fatalf("assistant.prepare: dir %v", p["dir"])
	}
	if _, err := s.Start(ctx, StartParams{Text: "x", Space: "qa-plain", Main: true}); err == nil {
		t.Fatal("a main conversation in a space")
	}
	if _, err := s.Start(ctx, StartParams{Text: "x", Space: "work"}); err == nil {
		t.Fatal("an unknown space")
	}
	// The assistant's own still get theirs.
	if _, err := s.Start(ctx, StartParams{Text: "今天的会"}); err != nil {
		t.Fatal(err)
	}
	if p := f.prepared[len(f.prepared)-1]; p["dir"] != compat.StateDir+"/assistant" {
		t.Fatalf("assistant's dir %v", p["dir"])
	}
}

// A health conversation's follow-up and routine keep the health space, so a run that starts a conversation starts it
// there; kb_update is refused; and a conversation the machine doesn't list can't be taken for the assistant's own.
func TestSpaceTasksAndRefusals(t *testing.T) {
	ctx := context.Background()
	f := spaceHub()
	s := newTestService(t, f)
	setSettings(t, s, func(v *Settings) { v.MachineID, v.Main = "server", "main-0000-0000" })

	if out, isErr := spaceTool(t, s, "sleep-000-0000", "schedule_followup", `{"at":"1h","prompt":"看看昨晚睡得怎么样","new_conversation":true}`); isErr {
		t.Fatalf("schedule_followup: %s", out)
	}
	if out, isErr := spaceTool(t, s, "sleep-000-0000", "schedule_followup", `{"title":"睡眠周报","prompt":"总结这周睡眠","cron":"0 9 * * *","new_conversation":true}`); isErr {
		t.Fatalf("schedule_followup cron: %s", out)
	}
	if out, isErr := spaceTool(t, s, "work-0000-0000", "schedule_followup", `{"at":"1h","prompt":"看看 CI","new_conversation":true}`); isErr {
		t.Fatalf("schedule_followup from the assistant's own: %s", out)
	}
	health, own := 0, 0
	for _, task := range snapshotSchedule(s, ctx).tasks {
		switch {
		case task.Space == testSpace:
			health++
		case task.Space == "" && task.CreatedBy == "assistant":
			own++
		}
	}
	if health != 2 || own != 1 {
		t.Fatalf("tasks in the health space %d, in the assistant's own %d", health, own)
	}

	// A caller the machine doesn't list is taken for the assistant's own: it never sees the health conversations.
	if out, _ := spaceTool(t, s, "gone-0000-0000", "agents_list", `{"kind":"conversations"}`); strings.Contains(out, "sleep-000") || strings.Contains(out, "steps-000") {
		t.Fatalf("an unlisted caller saw the health conversations: %s", out)
	}
}

// answerOutbound answers the next permission card on the phone (allow or not), checking it is tool's from conversation self
// and says what goes out.
func answerOutbound(t *testing.T, s *Service, self, tool, says string, allow bool) {
	t.Helper()
	answerOutboundIn(t, s, self, tool, says, "/home/me/.persona/tracks/qa-private", allow)
}

// answerOutboundIn is answerOutbound for a conversation in directory cwd.
func answerOutboundIn(t *testing.T, s *Service, self, tool, says, cwd string, allow bool) {
	t.Helper()
	go func() {
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
			if qs := s.pendingQuestions(); len(qs) == 1 {
				ix := qs[0]
				if ix.Kind != proto.IxPermission || ix.ToolName != tool || ix.SessionID != self || !strings.Contains(ix.Summary, says) ||
					ix.Cwd != cwd {
					t.Errorf("card: %+v", ix)
				}
				raw, _ := json.Marshal(proto.Resolution{Allow: &allow})
				if _, err := s.Action(context.Background(), Action{Op: "answer", InteractionID: ix.ID, Answer: raw}); err != nil {
					t.Error(err)
				}
				return
			}
		}
		t.Error("no card on the phone")
	}()
}

// The health space confirms handoffs to coding Agents and sees only its own schedules.
func TestSpaceOutbound(t *testing.T) {
	ctx := context.Background()
	f := spaceHub()
	f.sessions["server"] = append(f.sessions["server"], proto.Session{SessionID: "code-0000-0000", Cwd: "/home/me/src/app", Agent: "claude",
		Status: proto.StatusIdle, Title: "app"})
	f.sessions["server"] = append(f.sessions["server"], proto.Session{SessionID: "health-agent", Cwd: "/home/me/.persona/tracks/qa-private/work", Agent: "claude",
		Status: proto.StatusIdle, Title: "health Agent"})
	s := newTestService(t, f)
	setSettings(t, s, func(v *Settings) { v.MachineID, v.Main = "server", "main-0000-0000" })

	answerOutbound(t, s, "sleep-000-0000", "agent_send", "睡眠数据", false)
	out, isErr := spaceTool(t, s, "sleep-000-0000", "agent_send", `{"session_id":"health-agent","text":"把我的睡眠数据画成图"}`)
	if isErr || !strings.Contains(out, "declined") || len(f.agentSent) != 0 {
		t.Fatalf("declined agent_send: %s, sent %v", out, f.agentSent)
	}
	answerOutbound(t, s, "sleep-000-0000", "agent_send", "睡眠数据", true)
	if out, isErr := spaceTool(t, s, "sleep-000-0000", "agent_send", `{"session_id":"health-agent","text":"把我的睡眠数据画成图"}`); isErr || len(f.agentSent) != 1 {
		t.Fatalf("allowed agent_send: %s, sent %v", out, f.agentSent)
	}
	if out, isErr := spaceTool(t, s, "work-0000-0000", "agent_send", `{"session_id":"code-0000-0000","text":"跑一下测试"}`); isErr || len(f.agentSent) != 2 {
		t.Fatalf("the assistant's own agent_send asks nothing: %s, sent %v", out, f.agentSent)
	}
	if _, isErr := spaceTool(t, s, "sleep-000-0000", "schedule_followup", `{"title":"睡眠周报","prompt":"总结这周睡眠","cron":"0 9 * * *","new_conversation":true}`); isErr {
		t.Fatal("health routine")
	}
	if _, isErr := spaceTool(t, s, "work-0000-0000", "schedule_followup", `{"title":"CI 日报","prompt":"总结 CI","cron":"0 10 * * *","new_conversation":true}`); isErr {
		t.Fatal("assistant routine")
	}
	var healthID, ownID string
	for _, task := range snapshotSchedule(s, ctx).tasks {
		switch task.Title {
		case "睡眠周报":
			healthID = task.ID
		case "CI 日报":
			ownID = task.ID
		}
	}
	if out, _ := spaceTool(t, s, "sleep-000-0000", "list_followups", `{}`); !strings.Contains(out, healthID) || strings.Contains(out, ownID) {
		t.Fatalf("health's list_followups: %s", out)
	}
	if out, _ := spaceTool(t, s, "work-0000-0000", "list_followups", `{}`); strings.Contains(out, healthID) || !strings.Contains(out, ownID) {
		t.Fatalf("the assistant's list_followups: %s", out)
	}
	if _, isErr := spaceTool(t, s, "sleep-000-0000", "schedule_cancel", `{"id":"`+ownID+`"}`); !isErr {
		t.Fatal("health deleted the assistant's routine")
	}
	if _, isErr := spaceTool(t, s, "sleep-000-0000", "schedule_cancel", `{"id":"`+healthID+`"}`); isErr {
		t.Fatal("health could not delete its own routine")
	}
}
