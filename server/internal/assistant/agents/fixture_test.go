package agents

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type testClock struct {
	wallClock
	now   time.Time
	ticks chan time.Time
}

func (c *testClock) Now() time.Time { return c.now }

// WithTimeout never runs out: the domain's bounds on its own bookkeeping (three seconds to record an answer) would
// otherwise be the machine's to miss, and a loaded one did.
func (c *testClock) WithTimeout(ctx context.Context, _ time.Duration) (context.Context, context.CancelFunc) {
	return context.WithCancel(ctx)
}

func (c *testClock) Ticker(time.Duration) (<-chan time.Time, func()) {
	return c.ticks, func() {}
}

type testStore struct {
	*managerstore.Store
	updates chan struct{}
}

func (s *testStore) A2AUpdate(ctx context.Context, row managerstore.A2ARow, next *time.Time) (bool, error) {
	ok, err := s.Store.A2AUpdate(ctx, row, next)
	if ok {
		select {
		case s.updates <- struct{}{}:
		default:
		}
	}
	return ok, err
}

func (s *testStore) A2ACreate(ctx context.Context, row managerstore.A2ARow) (*managerstore.A2ARow, error) {
	created, err := s.Store.A2ACreate(ctx, row)
	if err == nil {
		select {
		case s.updates <- struct{}{}:
		default:
		}
	}
	return created, err
}

func (s *testStore) waitForUpdate(t *testing.T, what string, ready func() bool) {
	t.Helper()
	deadline := time.After(60 * time.Second) // fifty of these tests migrate a database each at the same time: with -race that alone can take 20 s
	for !ready() {
		select {
		case <-s.updates:
		case <-deadline:
			t.Fatalf("timed out waiting for %s", what)
		}
	}
}

type a2aTestHub struct {
	mu               sync.Mutex
	admit            sync.Mutex
	ids              atomic.Uint64
	cfg              assistantwire.A2AConfig
	clock            *testClock
	sessions         map[string][]proto.Session
	items            []proto.Item
	calls            []assistantwire.DeviceCall
	sendOutcome      func(context.Context, json.RawMessage, any) error
	resolveDir       func(machine, path string) (proto.Workspace, error)
	sendErr          error // the node's answer to session.send
	resumeErr        error // and to a resume
	startErr         error // and to an Agent's start
	prepare          func(Run) error
	delivered        string
	inputReceipt     proto.InputReceipt
	echoes           map[string]bool // client_msg_ids the node has seen
	sendRefusal      error
	starts           []map[string]any
	resumes          []map[string]any
	resumed          chan struct{}
	startedSessionID string
	deleted          Ref
	offline          map[string]bool
	unlisted         map[string]bool // computers that have not said yet what they run
	executable       func() string
	terminalLaunch   map[string]bool // launchers whose sessions lack Persona's MCP tools
	main             Ref             // the main conversation, none by default
	named            []Named         // what each start said that its caller named
	presets          func(machine string, byMain bool) PresetList
}

func a2aFixture(t *testing.T) (*Domain, *a2aTestHub, *testStore, assistantwire.A2AConfig, Caller, Ref) {
	t.Helper()
	database, err := managerstore.Open(t.Context(), dbtest.Path(t))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(database.Close)
	st := &testStore{Store: database, updates: make(chan struct{}, 1)}
	cfg := assistantwire.A2AConfig{}
	from, to := Ref{"mac", "caller-0001"}, Ref{"box", "runtime.worker-0001"}
	h := &a2aTestHub{
		cfg: cfg, resumed: make(chan struct{}, 4), echoes: map[string]bool{}, offline: map[string]bool{},
		clock: &testClock{now: time.Now(), ticks: make(chan time.Time, 1)},
		sessions: map[string][]proto.Session{
			from.Machine: {{SessionID: from.Session, Status: proto.StatusWorking, Agent: "codex", Title: "Planner", Cwd: "/code/project",
				Launcher: "codex", Model: "example-model", Effort: "high",
				SourceKind: "runtime", Capabilities: &proto.SessionCapabilities{Send: true, Read: true}}},
			to.Machine: {{SessionID: to.Session, Status: proto.StatusIdle, Agent: "pi", Title: "Builder",
				SourceKind: "runtime", Attached: true, Capabilities: &proto.SessionCapabilities{Send: true, Read: true}}},
		},
	}
	return h.domain(t, st), h, st, cfg, SessionCaller(from), to
}

func (h *a2aTestHub) domain(t *testing.T, st *testStore) *Domain {
	return New(Dependencies{
		Store: func() Store { return st }, Nodes: h, Machines: h, Visibility: h, Outbound: h, Launches: h, Admission: h,
		Clock: h.clock, RunContext: t.Context, NewSessionID: func() string { return fmt.Sprintf("session-%d", h.ids.Add(1)) }, NewID: func() string { return fmt.Sprintf("msg-%d", h.ids.Add(1)) },
		StartTimeout: func() time.Duration { return 2 * time.Minute }, Logf: t.Logf,
	})
}

func (h *a2aTestHub) Call(ctx context.Context, machine, method string, params, result any) error {
	data, err := json.Marshal(params)
	if err != nil {
		return err
	}
	call := assistantwire.DeviceCall{Device: machine, Method: method, Params: data}
	h.mu.Lock()
	defer h.mu.Unlock()
	h.calls = append(h.calls, call)
	switch method {
	case assistantwire.DeviceSessionSend:
		if h.sendOutcome != nil {
			return h.sendOutcome(ctx, data, result)
		}
		return h.sendErr
	case proto.MethodSessionEchoStatus:
		var p proto.SessionEchoParams
		_ = json.Unmarshal(data, &p)
		state := proto.EchoUnknown
		if h.echoes[p.ClientMsgID] {
			state = proto.EchoSeen
		}
		return fakeResult(result, proto.SessionEchoStatus{State: state, Input: h.inputReceipt})
	case assistantwire.DeviceSessionItems:
		return fakeResult(result, map[string]any{"items": h.items})
	case "workspace.resolve":
		if h.resolveDir != nil {
			var p struct{ Path string }
			_ = json.Unmarshal(data, &p)
			ws, rerr := h.resolveDir(machine, p.Path)
			if rerr != nil {
				return rerr
			}
			return fakeResult(result, ws)
		}
		return nil
	case assistantwire.DeviceSessionStart:
		p := params.(map[string]any)
		h.starts = append(h.starts, p)
		if h.startErr != nil {
			return h.startErr
		}
		id := p["session_id"].(string)
		if h.startedSessionID != "" {
			id = h.startedSessionID
		}
		launcher, _ := p["launcher"].(string)
		return fakeResult(result, map[string]any{"session": proto.Session{SessionID: id, Title: "Started", Launcher: launcher}})
	default:
		return nil
	}
}

func (h *a2aTestHub) Resume(_ context.Context, _ string, params map[string]any, result any) error {
	h.mu.Lock()
	h.resumes = append(h.resumes, params)
	err := h.resumeErr
	h.mu.Unlock()
	defer func() { h.resumed <- struct{}{} }()
	if err != nil {
		return err
	}
	return fakeResult(result, map[string]any{"session": proto.Session{SessionID: params["resume_session_id"].(string)}})
}

func fakeResult(result, value any) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return json.Unmarshal(raw, result)
}

// sends are the session.send calls the nodes got, each as its params.
func (h *a2aTestHub) sends() []map[string]any {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out []map[string]any
	for _, c := range h.calls {
		if c.Method == assistantwire.DeviceSessionSend {
			var p map[string]any
			_ = json.Unmarshal(c.Params, &p)
			p["machine"] = c.Device
			out = append(out, p)
		}
	}
	return out
}

func (h *a2aTestHub) setItems(items ...proto.Item) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.items = items
}

func (h *a2aTestHub) started() []map[string]any {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.starts)
}

func (h *a2aTestHub) resumedWith() []map[string]any {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.resumes)
}

// setSession changes session id on machine with change.
func (h *a2aTestHub) setSession(machine, id string, change func(*proto.Session)) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for i := range h.sessions[machine] {
		if h.sessions[machine][i].SessionID == id {
			change(&h.sessions[machine][i])
		}
	}
}

func (h *a2aTestHub) Session(_ context.Context, machine, id string) (proto.Session, bool, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, row := range h.sessions[machine] {
		if row.SessionID == id {
			return row, true, nil
		}
	}
	return proto.Session{}, false, nil
}
func (h *a2aTestHub) Sessions(_ context.Context, machine string) []proto.Session {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Clone(h.sessions[machine])
}
func (h *a2aTestHub) Unlisted(machine string) bool                       { return h.unlisted[machine] }
func (h *a2aTestHub) LegacyCodexSessions(string, string) []string        { return nil }
func (h *a2aTestHub) OpenTodo(context.Context, Ref) bool                 { return false }
func (h *a2aTestHub) Listed(Ref) (proto.Session, bool)                   { return proto.Session{}, false }
func (h *a2aTestHub) ExecutionMachine(_ context.Context, ref Ref) string { return ref.Machine }
func (h *a2aTestHub) Executable(context.Context, string) string {
	if h.executable != nil {
		return h.executable()
	}
	return ""
}
func (h *a2aTestHub) Delivered(error) string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.delivered
}

func (h *a2aTestHub) List(context.Context) []assistantwire.Device {
	return []assistantwire.Device{{ID: "mac", Name: "mac", Online: true}, {ID: "box", Name: "box", Online: true}}
}
func (h *a2aTestHub) Resolve(ctx context.Context, id string) (assistantwire.Device, bool) {
	for _, d := range h.List(ctx) {
		if d.ID == id {
			return d, true
		}
	}
	return assistantwire.Device{}, false
}
func (h *a2aTestHub) Lookup(ctx context.Context, id string) (assistantwire.Device, bool) {
	return h.Resolve(ctx, id)
}
func (h *a2aTestHub) Trusted(ctx context.Context, id string) bool {
	_, ok := h.Resolve(ctx, id)
	return ok
}
func (h *a2aTestHub) Offline(machine string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.offline[machine]
}

func (h *a2aTestHub) Config(context.Context) assistantwire.A2AConfig { return h.cfg }
func (h *a2aTestHub) Available(_ context.Context, ref Ref) bool      { return h.deleted != ref }
func (h *a2aTestHub) Main(_ context.Context, ref Ref) bool           { return h.main == ref }
func (h *a2aTestHub) Deleted(_ context.Context, ref Ref) bool        { return h.deleted == ref }
func (h *a2aTestHub) Archived(context.Context, Ref) bool             { return false }
func (h *a2aTestHub) Private(context.Context, Ref) bool              { return false }
func (h *a2aTestHub) PrivateLaunchPath(context.Context, string) bool { return false }
func (h *a2aTestHub) InTrack(s proto.Session) bool                   { return s.Space != "" }
func (h *a2aTestHub) HiddenByDirectory(string, proto.Session) bool   { return false }

func (h *a2aTestHub) AllowSend(context.Context, Ref) error   { return h.sendRefusal }
func (h *a2aTestHub) AllowLaunch(context.Context, Ref) error { return nil }

func (h *a2aTestHub) Tier(context.Context, string) (Run, error) { return Run{}, nil }
func (h *a2aTestHub) Presets(_ context.Context, machine string, byMain bool) PresetList {
	if h.presets == nil {
		return PresetList{}
	}
	return h.presets(machine, byMain)
}
func (h *a2aTestHub) Prepare(_ context.Context, _ assistantwire.Device, run Run, named Named, params map[string]any) error {
	h.named = append(h.named, named)
	run.Apply(params)
	if params["launcher"] == "agy" {
		params["host"] = proto.HostAgy
	}
	if h.prepare != nil {
		return h.prepare(run)
	}
	return nil
}
func (h *a2aTestHub) PersonaMCP(_ context.Context, _, launcher string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return !h.terminalLaunch[launcher]
}
func (h *a2aTestHub) StartUnknown(error) bool { return false }

func (h *a2aTestHub) Lock() func() {
	h.admit.Lock()
	return h.admit.Unlock
}
func (h *a2aTestHub) ParentTask(context.Context, Ref) (string, error) { return "", nil }
func (h *a2aTestHub) Legacy(context.Context) ([]DispatchTask, error)  { return nil, nil }
func (h *a2aTestHub) Active(ctx context.Context, ref Ref, age time.Duration) bool {
	row, found, _ := h.Session(ctx, ref.Machine, ref.Session)
	return SpawnActive(row, found, age)
}

func resultText(res proto.ToolResult) string { return res.Content[0].Text }

func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("..", "testdata", "prompts", name+".golden")
	if os.Getenv("UPDATE_GOLDEN") != "" {
		if err := os.WriteFile(path, []byte(got), 0o644); err != nil {
			t.Fatal(err)
		}
		return
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got != string(want) {
		t.Fatalf("%s\ngot: %q\nwant: %q", name, got, want)
	}
}
