package assistant

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/readsize"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A large fleet's default agents_list stays small enough for a preview, and keeps what a caller acts on: every id of
// the rows shown, model=, todo= and reuse=, the group that needs the user, and the way to the rows left out.
func TestAgentsListDefaultStaysSmallAndKeepsIdsAndHints(t *testing.T) {
	s, f := newQuietService(t)
	now := time.Now()
	words := strings.Repeat("a long conclusion the model does not need in full ", 20)
	var sessions []proto.Session
	for i := 0; i < 12; i++ {
		sessions = append(sessions, proto.Session{SessionID: fmt.Sprintf("work%04d", i), MachineID: "box", Cwd: fmt.Sprintf("/code/work%d", i),
			Agent: "claude", Title: "working", Status: proto.StatusIdle, State: proto.StateWorking, Model: "model-w", UpdatedAt: now.Add(-time.Duration(i) * time.Minute),
			LastText: words})
	}
	sessions = append(sessions, proto.Session{SessionID: "need0001", MachineID: "box", Cwd: "/code/need", Agent: "claude", Title: "needs you",
		Status: proto.StatusIdle, State: proto.StateNeedsYou, Model: "model-n", UpdatedAt: now, AttentionReason: words})
	for i := 0; i < 15; i++ {
		sessions = append(sessions, proto.Session{SessionID: fmt.Sprintf("idle%04d", i), MachineID: "box", Cwd: fmt.Sprintf("/code/idle%d", i),
			Agent: "claude", Title: "idle", Status: proto.StatusIdle, State: proto.StateIdle, Model: "model-i", UpdatedAt: now.Add(-time.Duration(i) * time.Hour / 10),
			Work: &proto.WorkState{Phase: proto.WorkDone, Line: words}, LastText: words})
	}
	for i := 0; i < 10; i++ {
		sessions = append(sessions, proto.Session{SessionID: fmt.Sprintf("endd%04d", i), MachineID: "box", Cwd: fmt.Sprintf("/code/endd%d", i),
			Agent: "claude", Title: "ended", Status: proto.StatusOffline, State: proto.StateOffline, Model: "model-e", UpdatedAt: now.Add(-time.Duration(i+1) * time.Minute),
			Work: &proto.WorkState{Phase: proto.WorkDone, Line: words}})
	}
	f.setSessions("box", sessions...)
	onBoxTask(t, s, "work0000", "", false)

	out, err := runJSON(t, s, "conv1", "agents_list", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if len(out) > readsize.ListPreview {
		t.Fatalf("agents_list is %d bytes:\n%s", len(out), out)
	}
	for _, want := range []string{"session_id=need0001", "model=model-n", "session_id=work0000", "model=model-w", "todo=", "reuse=agent_send", "session_id=idle0000"} {
		if !strings.Contains(out, want) {
			t.Errorf("agents_list lost %q:\n%s", want, out)
		}
	}
	if !strings.Contains(out, "agents_list state=ended") && !strings.Contains(out, "agents_list state=idle") && !strings.Contains(out, "agents_list state=working") {
		t.Errorf("rows were left out without saying which state lists them:\n%s", out)
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, "    conclusion:") || strings.HasPrefix(line, "    last said:") {
			if len(line) > readsize.FreeText+60 {
				t.Errorf("free text line is %d bytes: %s", len(line), line)
			}
		}
	}
	t.Logf("default agents_list for %d agents: %d bytes", len(sessions), len(out))
}

func TestAgentToolsShowTheRuntimeLauncherAndFoldedState(t *testing.T) {
	s, f := newQuietService(t)
	parent := boxAgent("wrap0001")
	parent.SourceKind, parent.SourceInstanceID, parent.Launcher = proto.SourceRuntime, "claude", "wrapped"
	parent.Status, parent.State = proto.StatusOffline, proto.StateOffline
	parent.Capabilities = &proto.SessionCapabilities{Send: true}
	parent.SetFold("", "", "", &proto.SessionChildren{Total: 1, Working: 1})
	stopped := boxAgent("stop0001")
	stopped.Status, stopped.State = proto.StatusOffline, proto.StateOffline
	f.setSessions("box", parent, stopped)

	list, err := runJSON(t, s, "conv1", "agents_list", map[string]any{"state": "working"})
	if err != nil || !strings.Contains(list, "[working]") || !strings.Contains(list, "instance=claude · launcher=wrapped") ||
		!strings.Contains(list, "session_id=wrap0001") || strings.Contains(list, "session_id=stop0001") {
		t.Fatalf("list: %s, %v", list, err)
	}
	for id, state := range map[string]string{"wrap0001": "working", "stop0001": "offline"} {
		read, err := runJSON(t, s, "conv1", "agent_read", map[string]any{"session_id": id})
		if err != nil || !strings.Contains(read, "("+state+", /code/"+id+")") {
			t.Errorf("read %s: %s, %v", id, read, err)
		}
	}
}

// agent_read bounds both default and explicit turns reads within the preview size unless full=true is passed.
func TestAgentReadDefaultIsAPreview(t *testing.T) {
	s, f := newQuietService(t)
	f.setSessions("box", boxAgent("aaaa0001"))
	var items []proto.Item
	for i := 0; i < 12; i++ {
		items = append(items,
			proto.Item{ID: fmt.Sprintf("u%d", i), Kind: proto.KindText, Role: "user", Text: fmt.Sprintf("question %d %s", i, strings.Repeat("q", 1800))},
			proto.Item{ID: fmt.Sprintf("a%d", i), Kind: proto.KindText, Role: "assistant", Text: fmt.Sprintf("answer %d %s", i, strings.Repeat("a", 1800))})
	}
	f.answerNode(DeviceSessionItems, func(string, json.RawMessage) (any, error) { return map[string]any{"items": items}, nil })

	for _, args := range []map[string]any{{"session_id": "aaaa0001"}, {"session_id": "aaaa0001", "turns": 2}} {
		out, err := runJSON(t, s, "conv1", "agent_read", args)
		if err != nil {
			t.Fatal(err)
		}
		if len(out) > readsize.TranscriptPreview+200 || !strings.HasPrefix(out, "[") || !strings.Contains(out, "agent_read with full=true") ||
			!strings.Contains(out, "answer 11 ") || strings.Contains(out, "answer 0 ") || strings.Count(out, "…") > 0 {
			t.Fatalf("preview read %v is %d bytes:\n%.400s", args, len(out), out)
		}
		if strings.Count(out, "Agent (/s/box/aaaa0001?at=a") == 0 || strings.Contains(out, "?at=u10): question 10 "+strings.Repeat("q", 100)) && !strings.Contains(out, strings.Repeat("q", 1800)) {
			t.Fatalf("a message was cut inside:\n%.400s", out)
		}
	}
	big, err := runJSON(t, s, "conv1", "agent_read", map[string]any{"session_id": "aaaa0001", "turns": 2, "full": true})
	if err != nil || len(big) < 30000 || len(big) > 40100 {
		t.Fatalf("a full=true read: %d bytes, %v", len(big), err)
	}
	t.Logf("agent_read full=true %d bytes", len(big))
}

func TestAgentReadSinceSeqAdvancesPastEmptyPagesAndSupportsToolOutputAndImages(t *testing.T) {
	s, f, root, parts := seatRequest(t, todoTestDB(t), "inspect")
	_, lead := attach(t, s, f, root.ID)
	worker := todoNow(s, parts[0].ID).Agents[0]

	// Build 90 raw items: items 1..60 are non-error tool results (render to 0 blocks by default),
	// items 61..63 are an image read + test command + final assistant text.
	var all []proto.Item
	for i := 1; i <= 60; i++ {
		all = append(all, proto.Item{ID: fmt.Sprintf("r%d", i), Seq: i, Kind: proto.KindToolResult, ToolUseID: fmt.Sprintf("u%d", i), Text: "quiet output"})
	}
	exitOK := 0
	all = append(all,
		proto.Item{ID: "tu-img", Seq: 61, Kind: proto.KindToolUse, ToolUseID: "call-img", ToolName: "Read", ToolInput: []byte(`{"file_path":"/work/screenshots/dark.png"}`)},
		proto.Item{ID: "img-dark", Seq: 62, Kind: proto.KindImage, ToolUseID: "call-img", Image: &proto.Image{Mime: "image/png", Lazy: true, Width: 1280, Height: 720, Size: 65536}},
		proto.Item{ID: "tu-test", Seq: 63, Kind: proto.KindToolUse, ToolUseID: "call-test", ToolName: "Bash", ToolInput: []byte(`{"command":"go test -race ./internal/textfmt"}`)},
		proto.Item{ID: "tr-test", Seq: 64, Kind: proto.KindToolResult, ToolUseID: "call-test", ToolName: "Bash", Text: "ok github.com/example/pkg 0.42s", Outcome: &proto.ToolOutcome{ExitCode: &exitOK}},
		proto.Item{ID: "msg-end", Seq: 65, Kind: proto.KindText, Role: "assistant", Text: "All tests and dark screenshot verified."},
	)

	var seenLimits []int
	f.answerNode(DeviceSessionItems, func(_ string, raw json.RawMessage) (any, error) {
		var p struct {
			AfterSeq *int `json:"after_seq"`
			Limit    int  `json:"limit"`
		}
		_ = json.Unmarshal(raw, &p)
		seenLimits = append(seenLimits, p.Limit)
		start := 0
		if p.AfterSeq != nil {
			start = min(max(*p.AfterSeq, 0), len(all))
		}
		lim := p.Limit
		if lim <= 0 {
			lim = 80
		}
		end := min(start+lim, len(all))
		return map[string]any{
			"items":      all[start:end],
			"to_seq":     end,
			"history":    "hist-1",
			"more_after": end < len(all),
		}, nil
	})

	// 1. Default since_seq=0 must advance past the 60 empty-rendering items instead of returning an empty page.
	res := leadCall(s, lead, "agent_read", map[string]any{"todo_id": parts[0].ID, "since_seq": 0})
	if res.IsError {
		t.Fatalf("supervisor agent_read(since_seq=0) failed: %s", resultText(res))
	}
	got := resultText(res)
	for _, want := range []string{
		"next_seq: 65",
		"/work/screenshots/dark.png",
		"image/png 1280x720 64KB item=img-dark",
		"All tests and dark screenshot verified.",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("since_seq=0 output missing %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "ok github.com/example/pkg") {
		t.Fatalf("default agent_read unexpectedly included non-error tool output:\n%s", got)
	}
	if len(seenLimits) < 2 || seenLimits[0] != readsize.SinceSeqPageLimit {
		t.Fatalf("expected multi-page scan with limit=%d, got limits=%v", readsize.SinceSeqPageLimit, seenLimits)
	}

	// 2. include_tool_output=true exposes bounded successful test output for remote verification.
	resWithOut := leadCall(s, lead, "agent_read", map[string]any{"todo_id": parts[0].ID, "since_seq": 60, "include_tool_output": true})
	if resWithOut.IsError {
		t.Fatalf("supervisor agent_read(include_tool_output=true) failed: %s", resultText(resWithOut))
	}
	outText := resultText(resWithOut)
	if !strings.Contains(outText, "✓ [exit 0] ok github.com/example/pkg 0.42s") || !strings.Contains(outText, "/s/"+worker.MachineID+"/"+worker.SessionID+"?at=img-dark") {
		t.Fatalf("include_tool_output output missing expected tool/image details:\n%s", outText)
	}
}
