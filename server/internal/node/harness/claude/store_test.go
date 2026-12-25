package claude

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func withState(path string) func(*Config) { return func(c *Config) { c.State = path } }

func readStored(t *testing.T, path string) []stored {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var list []stored
	if err := json.Unmarshal(raw, &list); err != nil {
		t.Fatal(err)
	}
	return list
}

// The first message titles a session nobody named, as the node titles a Claude session without a title of its own:
// never "Claude Code" or its folder's name once it has a message. A session is kept before anything lists it, and a
// node started again lists it under its id, not running, its conversation read from its transcript meanwhile, and
// resumes the same conversation with what it ran with.
func TestRuntimeKeepsItsSessionsAcrossARestart(t *testing.T) {
	t.Parallel()
	state := filepath.Join(t.TempDir(), "companions", "claude.json")
	f := connect(t, withState(state))
	_ = take(t, f.ctx, f.hello)
	p := f.start(t, "<persona-context kind=\"conversation-role\">Work here.</persona-context>\n\nReview the export layout", nil)
	_ = take(t, f.ctx, p.received)
	list := readStored(t, state)
	if len(list) != 1 || list[0].Session != sid || list[0].Launcher != "wrapped" || list[0].Mode != proto.ModePlan ||
		list[0].Model != "sonnet" || list[0].Effort != "high" || list[0].Title != "Review the export layout" ||
		list[0].TitleSource != proto.TitleSourcePrompt {
		t.Fatalf("state = %+v", list)
	}
	f.next(t, "runtime.sessions", has(`"title":"Review the export layout"`, `"title_source":"prompt"`))

	g := connect(t, withState(state))
	_ = take(t, g.ctx, g.hello)
	g.next(t, "runtime.sessions", has(`"session_id":"`+sid+`"`, `"status":"offline"`, `"title":"Review the export layout"`,
		`"title_source":"prompt"`, `"transcript":"`+sid+`"`))
	var resumed struct{ Session proto.Session }
	g.call(t, "session.resume", map[string]any{"resume_session_id": sid, "text": "Go on"}, &resumed)
	child := take(t, g.ctx, g.process)
	argv := strings.Join(child.spec.Args, " ")
	for _, flag := range []string{"--resume " + sid, "--permission-mode plan", "--model sonnet", "--effort high"} {
		if !strings.Contains(argv, flag) {
			t.Fatalf("argv %q lacks %q", argv, flag)
		}
	}
	if strings.Contains(argv, "--session-id") || !slices.Contains(child.spec.Env, "PERSONA_SESSION_ID="+sid) {
		t.Fatalf("resumed as another session: %q %v", argv, child.spec.Env)
	}
	if resumed.Session.SessionID != sid || resumed.Session.Title != "Review the export layout" {
		t.Fatalf("resumed row = %+v", resumed.Session)
	}
	// Running again, its items are the worker's: the row no longer names the transcript.
	g.next(t, "runtime.sessions", func(raw json.RawMessage) bool {
		return has(`"session_id":"`+sid+`"`)(raw) && !strings.Contains(string(raw), `"transcript"`)
	})
}

// A rewind goes on in another Claude session: after a restart the conversation resumes from that one, under the same id.
func TestRuntimeResumesTheClaudeSessionARewindWentOnIn(t *testing.T) {
	t.Parallel()
	const rewound = "b1234567-1234-4234-8234-123456789abc"
	state := filepath.Join(t.TempDir(), "claude.json")
	raw, _ := json.Marshal([]stored{{Session: sid, Native: rewound, Launcher: "wrapped", Cwd: t.TempDir(), Title: "Fixed title",
		TitleManual: true, TitleSource: proto.TitleSourceManual, UpdatedAt: time.Unix(100, 0)}})
	if err := os.WriteFile(state, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	f := connect(t, withState(state))
	_ = take(t, f.ctx, f.hello)
	f.next(t, "runtime.sessions", has(`"session_id":"`+sid+`"`, `"transcript":"`+rewound+`"`, `"title":"Fixed title"`, `"title_manual":true`))
	f.call(t, "session.send", map[string]any{"session_id": sid, "text": "Continue from the rewind"}, nil)
	child := take(t, f.ctx, f.process)
	if argv := strings.Join(child.spec.Args, " "); !strings.Contains(argv, "--resume "+rewound) {
		t.Fatalf("argv %q does not resume %s", argv, rewound)
	}
	if input := take(t, f.ctx, child.received); !strings.Contains(string(input), "Continue from the rewind") {
		t.Fatalf("resumed input = %s", input)
	}
}

// A session not used for longer than the node lists sessions not running is not listed again.
func TestRuntimeDropsSessionsTooOldToList(t *testing.T) {
	t.Parallel()
	state := filepath.Join(t.TempDir(), "claude.json")
	old := fakeClock{}.Now().Add(-storedFor - time.Second)
	raw, _ := json.Marshal([]stored{{Session: sid, Launcher: "wrapped", UpdatedAt: old}})
	if err := os.WriteFile(state, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if r := NewRuntime(Config{State: state, Clock: fakeClock{}}); len(r.sessions) != 0 || len(r.kept) != 0 {
		t.Fatalf("an old session was listed: %v", r.kept)
	}
}

// A launcher check runs a session of no one's: it is neither listed nor kept.
func TestLauncherCheckIsNotKept(t *testing.T) {
	t.Parallel()
	state := filepath.Join(t.TempDir(), "claude.json")
	r := NewRuntime(Config{State: state, Clock: fakeClock{}})
	s := r.newSession(launch{ID: sid, Launcher: "wrapped"})
	s.modelResult = make(chan checkResult, 1)
	c := &connection{Runtime: r}
	s.mu.Lock()
	c.recordInput(s, &input{id: "check", text: "Reply with OK"})
	s.mu.Unlock()
	if _, err := os.Stat(state); !os.IsNotExist(err) {
		t.Fatalf("a check was kept: %v", err)
	}
}

func TestTaskWorkerPlanToolDenyFollowsItsLaunchMode(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, mode string
		taskWorker bool
		deny       bool
	}{
		{"worker bypass", proto.ModeBypass, true, true},
		{"worker explicit plan", proto.ModePlan, true, false},
		{"worker default", proto.ModeDefault, true, false},
		{"unassigned bypass", proto.ModeBypass, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			state := filepath.Join(t.TempDir(), "claude.json")
			f := connect(t, withState(state))
			_ = take(t, f.ctx, f.hello)
			f.call(t, "session.start", map[string]any{"session_id": sid, "cwd": t.TempDir(), "launcher": "wrapped",
				"permission_mode": tc.mode, "task_worker": tc.taskWorker}, nil)
			worker := take(t, f.ctx, f.process)
			check := func(args []string) {
				t.Helper()
				i := slices.Index(args, "--disallowedTools")
				denied := i >= 0 && i+1 < len(args) && args[i+1] == "EnterPlanMode"
				if denied != tc.deny {
					t.Errorf("plan tool deny = %v, want %v", denied, tc.deny)
				}
				index := slices.Index(args, "--permission-mode")
				if index < 0 || index+1 >= len(args) || args[index+1] != tc.mode {
					t.Errorf("launch changed the configured mode %q", tc.mode)
				}
			}
			check(worker.spec.Args)

			g := connect(t, withState(state))
			_ = take(t, g.ctx, g.hello)
			g.call(t, "session.resume", map[string]any{"resume_session_id": sid, "text": "Continue."}, nil)
			resumed := take(t, g.ctx, g.process)
			check(resumed.spec.Args)
		})
	}
}
