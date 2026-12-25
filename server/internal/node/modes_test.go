package node

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/assistantrt"
	"github.com/shannon0321/jarvis/server/internal/node/harness/claude/terminal"
	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestTuiMode(t *testing.T) {
	const box = "────\n❯ \n────\n"
	cases := map[string]string{
		box + "  ⏸ manual mode on · ? for shortcuts · ← for agents": "default",
		box + "  ? for shortcuts":                               "default",
		box + "  ⏵⏵ accept edits on (shift+tab to cycle)":       "acceptEdits",
		box + "  ⏸ plan mode on (shift+tab to cycle)\n\n":       "plan",
		box + "  ⏵⏵ auto mode on (shift+tab to cycle)":          "auto",
		box + "  ⏵⏵ don't ask on (shift+tab to cycle)":          "dontAsk",
		box + "  ⏵⏵ bypass permissions on (shift+tab to cycle)": "bypassPermissions",
		// Chat text mentioning a mode, far above the footer, does not count.
		"I turned plan mode on for you\n" + box + "\n\n\n\n\n": "",
	}
	for screen, want := range cases {
		if got := terminal.Mode(screen); got != want {
			t.Errorf("terminal.Mode(%q) = %q, want %q", screen, got, want)
		}
	}
}

func TestValidModesAndFlags(t *testing.T) {
	if err := validModes("plan", "xhigh"); err != nil {
		t.Fatal(err)
	}
	if err := validModes("", "auto"); err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(effortLevels, effortAuto) || slices.Contains(proto.EffortLevels, effortAuto) {
		t.Fatal("auto is a level the app offers, not a picker slot")
	}
	for _, bad := range [][2]string{{"yolo", ""}, {"", "ultra"}, {"plan; rm -rf ~", ""}} {
		if validModes(bad[0], bad[1]) == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	if got := modeFlags("acceptEdits", "low"); got != " --permission-mode acceptEdits --effort low" {
		t.Errorf("flags %q", got)
	}
	// --effort rejects auto (Claude Code 2.1.316 warns and uses the default): auto is starting without the flag.
	if got := modeFlags("", "x;reboot"); got != " --effort 'x;reboot'" {
		t.Fatalf("a level of a catalog reaches the shell as it is: %q", got)
	}
	if got := modeFlags("plan", "auto"); got != " --permission-mode plan" {
		t.Errorf("auto flags %q", got)
	}
	if modeFlags("", "") != "" {
		t.Error("empty flags")
	}
}

func TestCurrentModesPrefersNewer(t *testing.T) {
	n := &Node{modes: map[string]sessionModes{}}
	old := time.Now().Add(-time.Minute)
	m := quickMeta{mode: "default", modeAt: old, effort: "high", effortAt: old}
	if mode, effort := n.currentModes("s", m); mode != "default" || effort != "high" {
		t.Fatalf("transcript only: %s %s", mode, effort)
	}
	n.noteModes("s", "plan", "") // set from the app after the transcript's last word
	if mode, effort := n.currentModes("s", m); mode != "plan" || effort != "high" {
		t.Fatalf("app wins: %s %s", mode, effort)
	}
	m.mode, m.modeAt = "auto", time.Now().Add(time.Second) // then the terminal changed it again
	if mode, _ := n.currentModes("s", m); mode != "auto" {
		t.Fatalf("newer transcript wins: %s", mode)
	}
}

type nopWriteCloser struct{ bytes.Buffer }

func (*nopWriteCloser) Close() error { return nil }

func TestSyncAssistantModesAuto(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.jsonl")
	if err := os.WriteFile(path, []byte("{}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(path)
	n := &Node{modes: map[string]sessionModes{}, paths: map[string]string{"s": path},
		metas: map[string]quickMeta{path: {size: st.Size(), mtime: st.ModTime()}}} // no reply yet
	out := &nopWriteCloser{}
	p := &assistantProc{id: "s"}
	p.stdin = &ackControlWriter{WriteCloser: out, p: p}
	sent := func() []any {
		var got []any
		for _, l := range strings.Split(strings.TrimSpace(out.String()), "\n") {
			if l == "" {
				continue
			}
			var r struct{ Request map[string]any }
			_ = json.Unmarshal([]byte(l), &r)
			got = append(got, r.Request["settings"].(map[string]any)["effortLevel"])
		}
		out.Reset()
		return got
	}

	n.noteModes("s", "", "high")
	if err := n.syncAssistantModes(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	if got := sent(); len(got) != 1 || got[0] != "high" {
		t.Fatalf("high: %v", got)
	}
	n.noteModes("s", "", "auto")
	if err := n.syncAssistantModes(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	if got := sent(); len(got) != 1 || got[0] != nil { // effortLevel: null
		t.Fatalf("auto: %v", got)
	}
	// The next reply runs at the model's default and the transcript says so; that must not pin it to medium.
	n.metas[path] = quickMeta{size: st.Size(), mtime: st.ModTime(), effort: "medium", effortAt: time.Now().Add(time.Minute)}
	if err := n.syncAssistantModes(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	if got := sent(); len(got) != 0 {
		t.Fatalf("re-sent after the reply: %v", got)
	}
}

// lineSink records what the node writes to an assistant process's stdin.
type lineSink struct {
	mu     sync.Mutex
	b      strings.Builder
	closed bool
}

func (s *lineSink) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *lineSink) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	return nil
}

func (s *lineSink) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// fakeAssistant puts a running Claude process (no real one) in the node's table.
func fakeAssistant(n *Node, id, startMode string) (*assistantProc, *lineSink) {
	sink := &lineSink{}
	p := &assistantProc{id: id, agent: "claude", launcher: "claude", cmd: &exec.Cmd{}, stdin: sink, exited: make(chan struct{}),
		ready: make(chan struct{}), mode: startMode, canBypass: startMode == proto.ModeBypass}
	p.stdin = &ackControlWriter{WriteCloser: sink, p: p}
	n.mu.Lock()
	n.procs[id] = p
	n.mu.Unlock()
	return p, sink
}

// The mode the app set on an assistant conversation wins over its transcript, however new the transcript's word,
// and survives the node (persisted with the session state): an old "default" there locked the main one in (#2416).
func TestAssistantAppModeWinsOverTranscript(t *testing.T) {
	n := assistantNode(t)
	n.modes = map[string]sessionModes{}
	const id = "11111111-2222-3333-4444-555555555555"
	var saved []sessions.Record
	n.state.SetPersistence(func(_ string, v sessions.Record) { saved = append(saved, v) })
	n.state.Put(id, sessions.Record{Launcher: "claude", Cwd: "/home/u/.persona/assistant"})

	if err := n.setModes(context.Background(), id, "acceptEdits", "high"); err != nil {
		t.Fatal(err)
	}
	if len(saved) != 2 || saved[1].AppMode != "acceptEdits" || saved[1].AppEffort != "high" || saved[1].Launcher != "claude" {
		t.Fatalf("not persisted with the session state: %+v", saved)
	}
	n.modes = map[string]sessionModes{} // the node restarted: only the hub's state is left
	m := quickMeta{mode: "default", modeAt: time.Now().Add(time.Hour), effort: "low", effortAt: time.Now().Add(time.Hour)}
	if mode, effort := n.currentModes(id, m); mode != "acceptEdits" || effort != "high" {
		t.Fatalf("transcript won over the app: %s %s", mode, effort)
	}
	// Setting the same again writes nothing.
	n.persistModes(id, "acceptEdits", "")
	if len(saved) != 2 {
		t.Fatalf("rewrote an unchanged mode: %d", len(saved))
	}
}

// bypassPermissions can't be set with a control request in a process started without it: an idle one ends, so the
// next message resumes in that mode; a busy one is left alone and no control request claims the switch.
func TestSetModesBypassOnAssistant(t *testing.T) {
	n := assistantNode(t)
	n.modes = map[string]sessionModes{}
	const id = "11111111-2222-3333-4444-555555555555"
	n.state.Put(id, sessions.Record{Launcher: "claude", Cwd: "/home/u/.persona/assistant"})

	// Other modes: a control request to the running process.
	p, sink := fakeAssistant(n, id, "")
	if err := n.setModes(context.Background(), id, "acceptEdits", ""); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(sink.String(), `"mode":"acceptEdits"`) || !strings.Contains(sink.String(), "set_permission_mode") {
		t.Fatalf("no control request: %q", sink.String())
	}

	// Busy: kept, and nothing sent for bypassPermissions.
	p.mu.Lock()
	p.busy = true
	p.mu.Unlock()
	before := sink.String()
	if err := n.setModes(context.Background(), id, proto.ModeBypass, ""); err != nil {
		t.Fatal(err)
	}
	n.mu.Lock()
	kept := n.procs[id] == p
	n.mu.Unlock()
	if !kept || sink.String() != before {
		t.Fatalf("busy process: kept %v, sent %q", kept, strings.TrimPrefix(sink.String(), before))
	}
	if !p.needsRestartFor(proto.ModeBypass) {
		t.Fatal("the switch should wait for a new process")
	}
	if mode, _ := n.modesOf(id); mode != proto.ModeBypass {
		t.Fatalf("mode shown: %s", mode)
	}

	// Idle: the process ends; the next message starts one with --permission-mode bypassPermissions (spawnClaude reads
	// modesOf).
	p.mu.Lock()
	p.busy = false
	p.mu.Unlock()
	if err := n.setModes(context.Background(), id, proto.ModeBypass, ""); err != nil {
		t.Fatal(err)
	}
	n.mu.Lock()
	_, running := n.procs[id]
	n.mu.Unlock()
	if running || !sink.closed {
		t.Fatalf("idle process not stopped: running %v, stdin closed %v", running, sink.closed)
	}
	if st, _ := n.state.Get(id); st.AppMode != proto.ModeBypass {
		t.Fatalf("not persisted: %+v", st)
	}

	// A process started in bypassPermissions switches away and back with control requests.
	q, sink2 := fakeAssistant(n, id, proto.ModeBypass)
	if err := n.setModes(context.Background(), id, "default", ""); err != nil {
		t.Fatal(err)
	}
	if err := n.setModes(context.Background(), id, proto.ModeBypass, ""); err != nil {
		t.Fatal(err)
	}
	if got := strings.Count(sink2.String(), "set_permission_mode"); got != 2 || q.needsRestartFor(proto.ModeBypass) {
		t.Fatalf("started in bypass: %d control requests %q", got, sink2.String())
	}
}

// ackControlWriter makes in-memory assistant fakes acknowledge the settings they accept.
type ackControlWriter struct {
	io.WriteCloser
	p *assistantProc
}

func (w *ackControlWriter) Write(b []byte) (int, error) {
	n, err := w.WriteCloser.Write(b)
	var request struct {
		Type      string `json:"type"`
		RequestID string `json:"request_id"`
	}
	if err == nil && json.Unmarshal(b, &request) == nil && request.Type == "control_request" {
		w.p.controlResponse(assistantrt.ControlResponse{RequestID: request.RequestID, Subtype: "success"})
	}
	return n, err
}
