package nodecmd

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/idlereap"
	"github.com/shannon0321/jarvis/server/internal/node"
	agydriver "github.com/shannon0321/jarvis/server/internal/node/harness/agy"
	"github.com/shannon0321/jarvis/server/internal/node/harness/claude"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
	"github.com/shannon0321/jarvis/server/internal/noderunner"
	"github.com/shannon0321/jarvis/server/internal/osproc"
)

// hostCaller is a runner's driver's way to the host: the connection serving it now, the next one while there is none.
type hostCaller func(ctx context.Context, method string, params, out any) error

// hostTickets issues a runner's session tool tickets through the host (runner.ticket): signed with the runner's
// instance, they hold across the host's restarts.
type hostTickets struct{ call hostCaller }

func (t *hostTickets) Issue(ctx context.Context, id string) (string, error) {
	var out struct {
		Ticket string `json:"ticket"`
	}
	err := t.call(ctx, "runner.ticket", map[string]string{"session_id": id}, &out)
	return out.Ticket, err
}

// runnerDriver is the driver a runner serves the host with, whichever kind.
type runnerDriver struct {
	serve func(context.Context, net.Conn) error
	busy  func() bool
	held  func() (int, bool) // harness.Generation's Held
	stop  func()
}

// runNodeRunner is `personad node runner --kind <kind>`: a built-in driver outside the resident host
// (noderunner), which the node service starts for each kind PERSONA_NODE_RUNNERS names. Its agents' processes and
// turns go on while the host is replaced; it dials runtime.sock again when the next host listens.
func runNodeRunner(ctx context.Context, args []string, b Build) error {
	fs := flag.NewFlagSet("node runner", flag.ContinueOnError)
	kind := fs.String("kind", "", "the driver: "+fmt.Sprint(noderunner.Externalized))
	if err := fs.Parse(args); err != nil {
		return err
	}
	gen := noderunner.Gen(b.Version) // the build it runs
	if fs.NArg() > 0 || !noderunner.Valid(*kind, gen) {
		return UsageError("usage: " + CommandName() + " node runner --kind <kind>")
	}
	if !noderunner.Supports(*kind) {
		return fmt.Errorf("the %s driver still runs in the node's host", *kind)
	}
	osproc.SealInherited()
	socket := node.RuntimeSocketPath()
	dir := filepath.Dir(socket)
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	logger := log.New(os.Stderr, "", log.LstdFlags)
	rec := noderunner.Record{Kind: *kind, Gen: gen, Instance: noderunner.NewInstance(), Exe: noderunner.Fingerprint(exe)}
	life, stop := context.WithCancel(ctx)
	defer stop()
	d, err := newRunnerDriver(life, rec, dir, exe, logger.Printf)
	if err != nil {
		return err
	}
	return noderunner.Run(life, noderunner.Options{Dir: noderunner.Dir(dir), Socket: socket, Record: rec,
		Serve: d.serve, Stop: d.stop, Idle: func() bool { return !d.busy() }, Held: d.held, Logf: logger.Printf})
}

// newRunnerDriver builds rec's driver as the host builds its own companion, with what the host knows asked of it.
func newRunnerDriver(ctx context.Context, rec noderunner.Record, dir, exe string, logf func(string, ...any)) (runnerDriver, error) {
	timed := func(call hostCaller) hostCaller {
		return func(ctx context.Context, method string, params, out any) error {
			ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			return call(ctx, method, params, out)
		}
	}
	switch rec.Kind {
	case "claude":
		var driver *claude.Runtime
		call := timed(func(ctx context.Context, m string, p, out any) error { return driver.HostCall(ctx, m, p, out) })
		driver = claude.NewRuntime(claudeRunnerConfig(ctx, rec, dir, exe, call, func() bool { return driver != nil }, logf))
		driver.Live(ctx)
		return runnerDriver{serve: func(c context.Context, conn net.Conn) error { return driver.Serve(c, conn) },
			busy: driver.Busy, held: driver.Held}, nil
	case "agy":
		var hostCall hostCaller
		hooks := noderunner.RemoteAgyHooks(rec, func(ctx context.Context, m string, p, out any) error { return hostCall(ctx, m, p, out) }, logf)
		home, _ := os.UserHomeDir()
		hooks.CLI = agydriver.FindExecutable(home, []string{"/opt/homebrew/bin", "/usr/local/bin"}) != ""
		hooks.Elder, hooks.Generation = func() bool { return noderunner.Elder(noderunner.Dir(dir), rec) }, rec.Gen
		driver, stop, err := noderunner.Agy(ctx, dir, exe, rec.Instance, hooks)
		if err != nil {
			return runnerDriver{}, err
		}
		hostCall = driver.HostCall
		driver.Live(ctx)
		return runnerDriver{serve: func(c context.Context, conn net.Conn) error { return driver.Serve(c, conn) },
			busy: driver.Busy, held: driver.Held, stop: stop}, nil
	}
	var driver *codex.Runtime
	call := timed(func(ctx context.Context, m string, p, out any) error { return driver.HostCall(ctx, m, p, out) })
	cfg := noderunner.CodexConfig(rec.Kind, dir, exe, func(name string) (codex.Profile, bool) { // the host's launchers
		var out struct {
			Profile codex.Profile `json:"profile"`
			OK      bool          `json:"ok"`
		}
		err := call(ctx, "runner.profile", map[string]string{"name": name, "kind": rec.Kind, "instance": rec.Instance}, &out)
		return out.Profile, err == nil && out.OK
	}, &hostTickets{call}, logf)
	cfg.Instance = rec.Instance
	driver = codex.NewRuntime(cfg)
	driver.Live(ctx)
	return runnerDriver{serve: func(c context.Context, conn net.Conn) error { return driver.Serve(c, conn) },
		busy: driver.Busy, held: driver.Held}, nil
}

func claudeRunnerConfig(ctx context.Context, rec noderunner.Record, dir, exe string, call hostCaller, ready func() bool, logf func(string, ...any)) claude.Config {
	var mu sync.Mutex
	var known []claude.LauncherSpec
	return claude.Config{
		Logf:     logf,
		Instance: rec.Instance,
		State:    filepath.Join(dir, "companions", "claude.json"),
		IdleTTL:  idlereap.TTL(os.Getenv(idlereap.EnvTTL)),
		Launchers: func(named, cwd string) []claude.LauncherSpec { // the host's, the last it gave while it is away
			var out []claude.LauncherSpec
			err := call(ctx, "runner.launchers", map[string]string{ // before its hello the host knows it by its kind and instance
				"kind": rec.Kind, "instance": rec.Instance, "launcher": named, "cwd": cwd}, &out)
			if cwd != "" && err == nil {
				return out
			}
			mu.Lock()
			defer mu.Unlock()
			if err == nil {
				known = out
			}
			return known
		},
		Transcript: func(id string) (out string) {
			if ready == nil || !ready() {
				return "" // State is still being read, and no host is served: a pending fork asks again as it opens
			}
			_ = call(ctx, "runner.transcript", map[string]string{"session_id": id}, &out)
			return out
		},
		TicketIssuer: func(id string) (string, string, error) {
			ticket, err := (&hostTickets{call}).Issue(ctx, id)
			if err != nil {
				return "", "", err
			}
			path := filepath.Join(dir, "session-tools", id, "mcp-config.json")
			return ticket, path, noderunner.WriteCompanionMCP(exe, id, path, ticket)
		},
		OnUnhandledEvent: func(e claude.UnhandledEvent) {
			logf("claude: unhandled %s %s: %s", e.SessionID, e.EventKind, e.Reason)
		},
	}
}
