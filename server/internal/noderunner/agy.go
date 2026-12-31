package noderunner

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/files"
	"github.com/shannon0321/jarvis/server/internal/node/folderaccess"
	agydriver "github.com/shannon0321/jarvis/server/internal/node/harness/agy"
	"github.com/shannon0321/jarvis/server/internal/node/harness/agy/agyhost"
	"github.com/shannon0321/jarvis/server/internal/node/harness/agy/agyruntime"
	"github.com/shannon0321/jarvis/server/internal/node/harness/skillscope"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// AgyHooks are what Antigravity's driver asks of the node's host: the host answers them itself, a runner through the
// host (runner.agy).
type AgyHooks struct {
	Known         func() []agyruntime.KnownSession
	Window        func(id, launcher, model string) int // a managed launcher's; 0 leaves it to the CLI's settings
	Launch        func(launcher string) (agyhost.Launch, error)
	TurnCompleted func(ctx context.Context, launcher string)
	QuerySQLite   func(ctx context.Context, db, q string, into any) error
	Unhandled     func(agyruntime.UnhandledEvent)
	Elder         func() bool // an older generation's runner still runs (Elder); nil in the host
	Generation    string      // the runner's own; empty in the host
	Logf          func(string, ...any)
	// CLI: the Antigravity CLI is installed (its terminal sessions get Persona's MCP).
	CLI bool
}

// AgyDataRoot is the Antigravity CLI's data directory in home.
func AgyDataRoot(home string) string {
	if dir := os.Getenv("ANTIGRAVITY_CLI_CONFIG_DIR"); dir != "" {
		return dir
	}
	return filepath.Join(home, ".gemini", "antigravity-cli")
}

func AgyHistory(root string) string { return filepath.Join(root, "agy-language-server", "history") }

// AgyStatePath is the resident Antigravity runner's saved inventory.
func AgyStatePath(root string) string {
	return filepath.Join(root, "agy-language-server", "sessions.json")
}

type agyClock struct{}

func (agyClock) Now() time.Time { return time.Now() }

// Agy is Antigravity's driver for the node directory root (runtime.sock's), run by program as instance, in the host or
// in a runner: its language-server hosts (those a run before left retired first) and its sessions beside root. stop
// ends the hosts' servers.
func Agy(ctx context.Context, root, program, instance string, h AgyHooks) (driver *agyruntime.Runtime, stop func(), err error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, nil, err
	}
	config, err := os.UserConfigDir()
	if err != nil {
		return nil, nil, err
	}
	data := AgyDataRoot(home)
	if h.CLI {
		if _, err := agyhost.PaneMCP(home, root, program, true); err != nil {
			h.Logf("agy: terminal MCP: %v", err)
		}
	}
	// The directory keeps the name earlier nodes gave it: it holds the session inventory and each session's profile.
	dir := filepath.Join(root, "agy-language-server")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, nil, err
	}
	managed := AgyHistory(root)
	hosts := agyhost.New(agyhost.Config{History: managed, Root: filepath.Join(dir, "hosts"), Config: config, Data: data, Home: home,
		NodeHome: root, Program: program, SkillMask: skillscope.AgyMask})
	if err := hosts.RetireLanguageServers(ctx); err != nil {
		h.Logf("agy: retire language-server hosts: %v", err)
	}
	reader := agydriver.New(agydriver.Dependencies{Clock: agyClock{}, Logf: h.Logf})
	var workspaceDirectory func(string) string
	if runtime.GOOS == "darwin" {
		fileService := files.New(files.Config{Home: home, Discovery: folderaccess.NewDiscovery(home)})
		physicalHome, _ := filepath.EvalSymlinks(home)
		workspaceDirectory = func(path string) string {
			dir := fileService.DiscoveredDirectory(path)
			if dir == physicalHome {
				return ""
			}
			return dir
		}
	}
	driver = agyruntime.NewRuntime(agyruntime.RuntimeConfig{
		Instance: instance, Home: home, Data: data, ManagedData: managed, State: AgyStatePath(root), Logf: h.Logf,
		IdleTTL: agyruntime.IdleTTL(os.Getenv), MediaBudget: agyruntime.MediaBudget(os.Getenv), OnUnhandledEvent: h.Unhandled, OnTurnCompleted: h.TurnCompleted,
		Known: h.Known, WorkspaceDirectory: workspaceDirectory, OwnsSession: hosts.OwnsSession, DisownSession: hosts.DisownSession, CheckPresence: hosts.CheckPresence, QuerySQLite: h.QuerySQLite,
		RefreshBinding: hosts.RefreshBinding, Elder: h.Elder, Generation: h.Generation,
		CheckLauncher: func(ctx context.Context, name string) proto.LauncherCheck {
			launch, err := h.Launch(name)
			if err != nil {
				return proto.LauncherCheck{Error: err.Error()}
			}
			return hosts.Check(ctx, launch)
		},
		HostSignedIn: func(ctx context.Context, name string) bool {
			launch, err := h.Launch(name)
			return err == nil && hosts.HostSignedIn(ctx, launch)
		},
		History: func(id string) ([]proto.Item, error) {
			history, err := reader.Read(agydriver.Ref{Root: agyruntime.ConversationRoot(data, managed, id), Conversation: id})
			if err != nil {
				return nil, err
			}
			return history.Items(), nil
		},
		ContextHistory: func(id string) agydriver.ContextSnapshot {
			history, err := reader.Summary(agydriver.Ref{Root: agyruntime.ConversationRoot(data, managed, id), Conversation: id})
			if err != nil {
				return agydriver.ContextSnapshot{}
			}
			return history.NativeContext()
		},
		Window: func(id, launcher, model string) int {
			if window := h.Window(id, launcher, model); window > 0 {
				return window
			}
			var settings struct {
				ContextWindow string `json:"contextWindow"`
			}
			if raw, err := os.ReadFile(filepath.Join(data, "settings.json")); err == nil {
				_ = json.Unmarshal(raw, &settings)
			}
			return agydriver.ParseContextWindowPreset(settings.ContextWindow)
		},
		Start: func(ctx context.Context, session, cwd, launcher, ticket string, profile agyruntime.ServerProfile) (agyruntime.Server, error) {
			launch, err := h.Launch(launcher)
			if err != nil {
				return nil, err
			}
			return hosts.Start(ctx, session, cwd, launch, &agyhost.Binding{SessionID: session, Ticket: ticket},
				agyhost.Profile{NativeHistory: profile.NativeHistory, ReadOnly: profile.ReadOnly, Bypass: profile.Bypass, Window: profile.Window, ContextPreset: profile.ContextPreset, CompactOverride: profile.CompactOverride, Assistant: profile.Assistant})
		},
	})
	return driver, hosts.StopAll, nil
}

// agyCall is one of Antigravity's hooks asked of the host by a runner (runner.agy).
type agyCall struct {
	Kind      string `json:"kind"`
	Instance  string `json:"instance"`
	Op        string `json:"op"`
	SessionID string `json:"session_id,omitempty"`
	Launcher  string `json:"launcher,omitempty"`
	Model     string `json:"model,omitempty"`
	DB        string `json:"db,omitempty"`
	Query     string `json:"query,omitempty"`
}

// AnswerAgy answers a runner's runner.agy call with the host's own hooks.
func AnswerAgy(ctx context.Context, h AgyHooks, op, session, launcher, model, db, query string) (any, error) {
	switch op {
	case "known":
		return h.Known(), nil
	case "window":
		return h.Window(session, launcher, model), nil
	case "launch":
		return h.Launch(launcher)
	case "turn":
		h.TurnCompleted(ctx, launcher)
		return true, nil
	case "sqlite":
		var out json.RawMessage
		err := h.QuerySQLite(ctx, db, query, &out)
		return out, err
	}
	return nil, errors.New("unknown runner.agy op " + op)
}

// RemoteAgyHooks are Antigravity's hooks of a runner (rec): each asks the host (call: the driver's HostCall). A hook
// the host cannot answer now answers as the host's would with nothing known.
func RemoteAgyHooks(rec Record, call func(ctx context.Context, method string, params, out any) error, logf func(string, ...any)) AgyHooks {
	ask := func(ctx context.Context, c agyCall, out any) error {
		c.Kind, c.Instance = rec.Kind, rec.Instance
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		return call(ctx, "runner.agy", c, out)
	}
	return AgyHooks{Logf: logf, CLI: true,
		Known: func() (out []agyruntime.KnownSession) {
			_ = ask(context.Background(), agyCall{Op: "known"}, &out)
			return out
		},
		Window: func(id, launcher, model string) (out int) {
			_ = ask(context.Background(), agyCall{Op: "window", SessionID: id, Launcher: launcher, Model: model}, &out)
			return out
		},
		Launch: func(launcher string) (out agyhost.Launch, err error) {
			err = ask(context.Background(), agyCall{Op: "launch", Launcher: launcher}, &out)
			return out, err
		},
		TurnCompleted: func(ctx context.Context, launcher string) {
			_ = ask(ctx, agyCall{Op: "turn", Launcher: launcher}, nil)
		},
		QuerySQLite: func(ctx context.Context, db, q string, into any) error {
			var raw json.RawMessage
			if err := ask(ctx, agyCall{Op: "sqlite", DB: db, Query: q}, &raw); err != nil {
				return err
			}
			if len(raw) == 0 || string(raw) == "null" {
				return nil
			}
			return json.Unmarshal(raw, into)
		},
		Unhandled: func(e agyruntime.UnhandledEvent) { logf("agy: unhandled %s %s: %s", e.SessionID, e.Event, e.Reason) },
	}
}
