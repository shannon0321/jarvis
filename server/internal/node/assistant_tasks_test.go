package node

import (
	"io"
	"log"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/host"
	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

func assistantNode(t *testing.T) *Node {
	t.Helper()
	return &Node{home: t.TempDir(), paths: map[string]string{}, files: map[string]*transcript.File{}, procs: map[string]*assistantProc{},
		agents: map[string]host.Agent{}, state: newState(), logger: log.New(io.Discard, "", 0),
		metas: map[string]quickMeta{}, bgScans: map[string]*bgScan{}} // a model recovery reads the transcript's meta (#10277)
}

// claude -p reports its running background tasks and monitors (background_tasks_changed); the process waiting on
// them must outlive the idle timeout, and the list goes into the session state for after a restart.
func TestAssistantWithBackgroundTasksIsNotReaped(t *testing.T) {
	n := assistantNode(t)
	const id = "11111111-2222-3333-4444-555555555555"
	n.state.Put(id, sessions.Record{Launcher: "claude", Cwd: "/home/u/.persona/assistant"})
	p := &assistantProc{id: id}
	stream := func(lines ...string) { n.readAssistant(p, strings.NewReader(strings.Join(lines, "\n")+"\n")) }

	stream(`{"type":"system","subtype":"background_tasks_changed","tasks":[{"task_id":"b1","task_type":"local_bash","description":"Sleep 23 minutes"}]}`,
		`{"type":"result","subtype":"success"}`)
	if st, _ := n.state.Get(id); len(st.Tasks) != 1 || st.Tasks[0] != "Sleep 23 minutes" {
		t.Fatalf("remembered tasks %v", st.Tasks)
	}
	later := time.Now().Add(21 * time.Minute)
	p.mu.Lock()
	reap := p.reapable(later)
	forgotten := p.reapable(time.Now().Add(12*time.Hour + time.Minute))
	p.mu.Unlock()
	if reap {
		t.Fatal("an idle process with a background task running was reaped")
	}
	if !forgotten {
		t.Fatal("a process idle past the background task idle limit should go even with tasks")
	}

	stream(`{"type":"system","subtype":"background_tasks_changed","tasks":[]}`)
	p.mu.Lock()
	reap = p.reapable(time.Now().Add(21 * time.Minute))
	p.mu.Unlock()
	if !reap {
		t.Fatal("with its tasks done the process is reaped after the idle timeout again")
	}
	if st, _ := n.state.Get(id); len(st.Tasks) != 0 {
		t.Fatalf("finished tasks still remembered: %v", st.Tasks)
	}
}
