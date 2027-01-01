package manager

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/bus"
	"github.com/shannon0321/jarvis/server/internal/managerconf"
	"github.com/shannon0321/jarvis/server/internal/update"
)

// The names the hub's setup prints are the ones install --builtin uses.
func TestBuiltinServiceNames(t *testing.T) {
	if unitName(assistantwire.AssistantID) != managerconf.BuiltinService+".service" || launchdLabel(assistantwire.AssistantID) != managerconf.BuiltinLabel {
		t.Fatalf("%s %s", unitName(assistantwire.AssistantID), launchdLabel(assistantwire.AssistantID))
	}
	unit := builtinUnit("/home/someone/.persona/bin/personad", "/home/someone/.persona", false)
	for _, line := range []string{`ExecStart="/home/someone/.persona/bin/personad" assistant`, `Environment="PERSONA_ASSISTANT_DEPLOY=service"`,
		`Environment="PERSONA_HOME=/home/someone/.persona"`, "Restart=always", "RestartPreventExitStatus=2", "WantedBy=default.target"} {
		if !strings.Contains(unit, line+"\n") {
			t.Errorf("unit has no %q:\n%s", line, unit)
		}
	}
	plist := builtinPlist("/Users/someone/.persona/bin/personad", "/Users/someone/.persona", "/Users/someone", false)
	for _, part := range []string{"<string>" + managerconf.BuiltinLabel + "</string>",
		"<string>/Users/someone/.persona/bin/personad</string><string>assistant</string>",
		"<key>PERSONA_ASSISTANT_DEPLOY</key><string>service</string>", "<key>PERSONA_HOME</key><string>/Users/someone/.persona</string>",
		"<string>/Users/someone/.persona/managers/assistant/manager.log</string>"} {
		if !strings.Contains(plist, part) {
			t.Errorf("plist has no %q:\n%s", part, plist)
		}
	}
}

// joinCounter is builtinHub counting the trades it was asked for.
func joinCounter(t *testing.T) (*httptest.Server, func() int) {
	t.Helper()
	var mu sync.Mutex
	n := 0
	joins := builtinJoins()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Only a trade counts: a Persona node on the machine running these tests probes this server among an agent's
		// ports with a GET / of its own (node/ports.go), which is no join.
		if r.Method == http.MethodPost && r.URL.Path == bus.JoinPath {
			mu.Lock()
			n++
			mu.Unlock()
		}
		joins.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv, func() int { mu.Lock(); defer mu.Unlock(); return n }
}

type fakeServices struct {
	calls  []string
	active bool
}

func (f *fakeServices) env(t *testing.T, goos string) (*env, *bytes.Buffer) {
	t.Helper()
	var out bytes.Buffer
	home, _ := os.UserHomeDir()
	return &env{stdout: &out, goos: goos, home: home, uid: 501, exe: func() (string, error) { return "/opt/personad", nil },
		look:   func(name string) (string, error) { return "/usr/bin/" + name, nil },
		getenv: func(string) string { return "" },
		run: func(_ context.Context, name string, args ...string) (string, error) {
			call := name + " " + strings.Join(args, " ")
			f.calls = append(f.calls, call)
			if (strings.Contains(call, "is-active") || strings.HasPrefix(call, "launchctl print")) && !f.active {
				return "inactive\n", errors.New("exit status 3")
			}
			return "", nil
		}}, &out
}

func (f *fakeServices) called(prefix string) bool {
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			return true
		}
	}
	return false
}

// install --builtin: not bound and no code, nothing is installed (exit 2). With --join and a code it binds, writes the
// unit and starts it. Again with a code while the hub takes its token: the binding stays (the code is not traded) and
// the running service is left alone. When the hub no longer takes it, the code binds it again and the service
// restarts on the new binding.
func TestInstallBuiltinSystemd(t *testing.T) {
	home := isolate(t)
	data := filepath.Join(home, ".persona")
	srv, trades := joinCounter(t)
	defer func(f func(context.Context, *assistant.ManagerConfig) error) { probeToken = f }(probeToken)
	taken := true
	probeToken = func(_ context.Context, c *assistant.ManagerConfig) error {
		if c.Hub != srv.URL || c.Token != "jb_builtin" {
			t.Errorf("probed %+v", c)
		}
		if taken {
			return nil
		}
		return bus.ErrRevoked
	}
	f := &fakeServices{}
	e, out := f.env(t, "linux")
	unit := filepath.Join(home, ".config", "systemd", "user", "persona-manager-assistant.service")

	if err := cmdInstallBuiltin(context.Background(), e, []string{"--builtin"}); !errors.As(err, new(ConfigError)) || fileExists(unit) {
		t.Fatalf("not bound: %v, unit there: %v", err, fileExists(unit))
	}
	if err := cmdInstallBuiltin(context.Background(), e, []string{"--builtin", "--join", srv.URL}); !errors.As(err, new(ConfigError)) ||
		!strings.Contains(err.Error(), managerconf.BuiltinCodeEnv) || trades() != 0 {
		t.Fatalf("no code: %v", err)
	}

	e.getenv = func(k string) string {
		if k == managerconf.BuiltinCodeEnv {
			return "mi_builtin"
		}
		return ""
	}
	if err := cmdInstallBuiltin(context.Background(), e, []string{"--builtin", "--join", srv.URL}); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if b, err := managerconf.ReadBinding(data); err != nil || b.Token != "jb_builtin" || b.Hub != srv.URL || trades() != 1 {
		t.Fatalf("binding %+v %v, trades %d", b, err, trades())
	}
	text, err := os.ReadFile(unit)
	if err != nil || !strings.Contains(string(text), `ExecStart="/opt/personad" assistant`) || !strings.Contains(string(text), `PERSONA_HOME=`+data+`"`) {
		t.Fatalf("unit %s %v", text, err)
	}
	for _, c := range []string{"systemctl --user daemon-reload", "systemctl --user enable persona-manager-assistant.service", "systemctl --user restart persona-manager-assistant.service"} {
		if !f.called(c) {
			t.Fatalf("no %q in %v", c, f.calls)
		}
	}

	// Again: the hub takes its token, the service runs: nothing traded, nothing restarted.
	f.calls, f.active = nil, true
	out.Reset()
	if err := cmdInstallBuiltin(context.Background(), e, []string{"--builtin", "--join", srv.URL}); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if trades() != 1 || f.called("systemctl --user restart") || !strings.Contains(out.String(), "Binding: kept") {
		t.Fatalf("trades %d, calls %v\n%s", trades(), f.calls, out)
	}

	// The hub refuses its token now (bound again elsewhere, a hub back in child mode): the code binds it again.
	taken = false
	f.calls = nil
	if err := cmdInstallBuiltin(context.Background(), e, []string{"--builtin", "--join", srv.URL}); err != nil {
		t.Fatal(err)
	}
	if trades() != 2 || !f.called("systemctl --user restart persona-manager-assistant.service") {
		t.Fatalf("trades %d, calls %v", trades(), f.calls)
	}

	// status, then uninstall: the unit goes, the binding stays.
	out.Reset()
	if err := cmdStatus(context.Background(), e, nil); err != nil || !strings.Contains(out.String(), "Built-in manager (assistant)") ||
		!strings.Contains(out.String(), "Binding: hub "+srv.URL) {
		t.Fatalf("status %v\n%s", err, out)
	}
	if err := Main(context.Background(), update.Build{}, []string{"uninstall", "--builtin", "extra"}, out); !errors.Is(err, errUsage) {
		t.Fatalf("uninstall with more: %v", err)
	}
	if err := cmdUninstallBuiltin(context.Background(), e, []string{"--builtin"}); err != nil || fileExists(unit) ||
		!f.called("systemctl --user disable --now persona-manager-assistant.service") {
		t.Fatalf("uninstall %v %v", err, f.calls)
	}
	if _, err := managerconf.ReadBinding(data); err != nil {
		t.Fatalf("binding after uninstall: %v", err)
	}
}

// What stops the install stops it before the code is spent: no systemd user instance, another system.
func TestInstallBuiltinChecksFirst(t *testing.T) {
	isolate(t)
	srv, trades := joinCounter(t)
	for _, c := range []struct {
		goos      string
		noSystemd bool
	}{{"linux", true}, {"windows", false}} {
		f := &fakeServices{}
		e, _ := f.env(t, c.goos)
		if c.noSystemd {
			e.look = func(string) (string, error) { return "", os.ErrNotExist }
		}
		j := builtinJoin{hub: srv.URL, code: "mi_builtin", always: true}
		if err := e.installBuiltin(context.Background(), dataDir(), j); err == nil || trades() != 0 {
			t.Fatalf("%s: %v, trades %d", c.goos, err, trades())
		}
	}
}

// join --builtin --install binds and installs; the code is always traded, and a service on the old binding restarts.
func TestJoinBuiltinInstall(t *testing.T) {
	home := isolate(t)
	srv, trades := joinCounter(t)
	f := &fakeServices{active: true}
	e, out := f.env(t, "darwin")
	if err := cmdJoin(context.Background(), e, []string{"--builtin", srv.URL, "mi_builtin", "--install"}); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	plist := filepath.Join(home, "Library", "LaunchAgents", managerconf.BuiltinLabel+".plist")
	if trades() != 1 || !fileExists(plist) || !f.called("launchctl bootstrap gui/501 "+plist) {
		t.Fatalf("trades %d, calls %v", trades(), f.calls)
	}
	// The same again: traded again (join always trades), the agent unchanged and loaded, so kickstarted.
	f.calls = nil
	if err := cmdJoin(context.Background(), e, []string{"--builtin", srv.URL, "mi_builtin", "--install"}); err != nil {
		t.Fatal(err)
	}
	if trades() != 2 || !f.called("launchctl kickstart -k gui/501/"+managerconf.BuiltinLabel) || f.called("launchctl bootstrap") {
		t.Fatalf("trades %d, calls %v", trades(), f.calls)
	}
}

// newBinaryEnv runs RunBuiltin's watch fast in a test: bound, running from a file of its own (bin) that answers
// `version -v`, the manager a stand-in (main), restart counted (exec fails with execErr, else as though it started
// again). It returns bin; write puts a new file there as an update does (renamed over it).
func newBinaryEnv(t *testing.T, execErr error) (bin string, write func(script string, mode os.FileMode), restarts *atomic.Int64) {
	t.Helper()
	home := isolate(t)
	if err := managerconf.WriteBinding(filepath.Join(home, ".persona"), managerconf.Binding{Hub: "http://127.0.0.1:1", Token: "t"}); err != nil {
		t.Fatal(err)
	}
	type saved struct {
		check, idle time.Duration
		restart     func([]string) error
		running     func() (string, os.FileInfo, bool)
		main        func(context.Context, update.Build, io.Reader, MainHooks) error
	}
	old := saved{binaryCheck, idleCheck, restart, runningBinary, runAssistant}
	t.Cleanup(func() {
		binaryCheck, idleCheck, restart, runningBinary, runAssistant = old.check, old.idle, old.restart, old.running, old.main
	})
	binaryCheck, idleCheck = 5*time.Millisecond, 5*time.Millisecond
	bin = filepath.Join(home, "personad")
	n := 0
	write = func(script string, mode os.FileMode) {
		n++
		tmp := fmt.Sprintf("%s.new%d", bin, n)
		if err := os.WriteFile(tmp, []byte(script), mode); err != nil {
			t.Error(err)
		}
		if err := os.Rename(tmp, bin); err != nil {
			t.Error(err)
		}
	}
	write(goodBinary, 0o755)
	runningBinary = func() (string, os.FileInfo, bool) {
		fi, err := os.Stat(bin)
		return bin, fi, err == nil
	}
	restarts = &atomic.Int64{}
	restart = func([]string) error {
		restarts.Add(1)
		if execErr != nil {
			return execErr
		}
		cancelAfterRestart() // as though this process were another now: the test's RunBuiltin ends
		return nil
	}
	return bin, write, restarts
}

// cancelAfterRestart ends the RunBuiltin of a test whose restart "worked" (set by runBuiltin).
var cancelAfterRestart = func() {}

const goodBinary = "#!/bin/sh\necho personad test\n"

// runBuiltin runs RunBuiltin until done is closed (or a restart worked), with main standing in for the manager:
// it is given the idle the manager would give, and runs until its context ends. It returns the output, how many
// times the manager ran, and RunBuiltin's error.
func runBuiltin(t *testing.T, idle func(context.Context) (bool, string), during func(run int), done <-chan struct{}) (string, int, error) {
	t.Helper()
	var out syncBuffer
	runs, err := runBuiltinTo(t, &out, idle, during, done)
	return out.String(), runs, err
}

// runBuiltinTo is runBuiltin writing to out, for a test that waits on a line while RunBuiltin runs.
func runBuiltinTo(t *testing.T, out *syncBuffer, idle func(context.Context) (bool, string), during func(run int), done <-chan struct{}) (int, error) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cancelAfterRestart = cancel
	t.Cleanup(func() { cancelAfterRestart = func() {} })
	go func() {
		select {
		case <-done:
			cancel()
		case <-ctx.Done():
		}
	}()
	// A test that goes wrong ends here rather than at go test's timeout.
	guard := time.AfterFunc(20*time.Second, func() {
		t.Errorf("RunBuiltin did not end")
		cancel()
	})
	defer guard.Stop()
	var runs atomic.Int64
	runAssistant = func(run context.Context, _ update.Build, _ io.Reader, h MainHooks) error {
		if run.Err() != nil { // after a restart that "worked": this process would be another one by now
			return nil
		}
		n := int(runs.Add(1))
		if h.Ready != nil {
			h.Ready(testReload(func(ctx context.Context) (func() bool, string) {
				if ok, why := idle(ctx); !ok {
					return nil, why
				}
				return func() bool { return true }, ""
			}))
		}
		if during != nil {
			go during(n)
		}
		<-run.Done()
		return nil
	}
	err := RunBuiltin(ctx, update.Build{}, out)
	return int(runs.Load()), err
}

// syncBuffer is a strings.Builder for writers on several goroutines.
type syncBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// waitFor polls cond for up to 5 seconds.
func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatalf("timed out waiting for %s", what)
}

func testReload(check assistant.Idle) ServiceReload {
	return ServiceReload{Check: check, PauseTools: func() func() { return func() {} }}
}

// A verified replacement can take over as soon as the first probe's drain has finished.
func TestBuiltinReloadAfterDrain(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "manager")
		if err := os.WriteFile(path, []byte("replacement"), 0o755); err != nil {
			t.Fatal(err)
		}
		old := checkBinary
		defer func() { checkBinary = old }()
		checkBinary = func(context.Context, string) error { return nil }
		watch := &binaryWatch{path: path, out: io.Discard}
		start := time.Now()
		ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
		defer cancel()
		var probes int
		probe := func(context.Context) (func() bool, string) {
			probes++
			if probes == 1 {
				return nil, "busy"
			}
			return func() bool { return probes == 3 }, "" // a call got in during probe two
		}
		// Drive the reconciliation tick with virtual time. An OS watcher is
		// external I/O and would prevent the clock from advancing.
		reload := testReload(probe)
		if !watch.monitor(ctx, func() *ServiceReload { return &reload }, nil, nil) || probes != 3 {
			t.Fatalf("still waiting for the replacement after %v", time.Since(start))
		}
	})
}

func TestWithdrawnManagerCandidateReopensTools(t *testing.T) {
	for _, ready := range []bool{false, true} {
		t.Run(fmt.Sprintf("ready=%t", ready), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				path := filepath.Join(t.TempDir(), "manager")
				if err := os.WriteFile(path, []byte("candidate"), 0o755); err != nil {
					t.Fatal(err)
				}
				candidate, err := os.Stat(path)
				if err != nil {
					t.Fatal(err)
				}
				w := &binaryWatch{path: path, out: io.Discard}
				var pauses, releases, checks int
				reload := ServiceReload{
					PauseTools: func() func() {
						pauses++
						return func() { releases++ }
					},
					Check: func(context.Context) (func() bool, string) {
						checks++
						if checks == 3 {
							if err := os.Remove(path); err != nil {
								t.Error(err)
							}
							if ready {
								return func() bool { return true }, ""
							}
						}
						return nil, "busy"
					},
				}
				ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
				defer cancel()
				if w.waitIdle(ctx, candidate, func() *ServiceReload { return &reload }) || ctx.Err() != nil ||
					pauses != 1 || releases != 1 || checks != 3 {
					t.Fatalf("paused %d, released %d, checked %d: %v", pauses, releases, checks, ctx.Err())
				}
			})
		})
	}
}

// (a) A new binary that runs: the manager starts again on it only once it is idle, saying what it waits for.
func TestBuiltinNewBinaryWaitsForIdle(t *testing.T) {
	_, write, restarts := newBinaryEnv(t, nil)
	var busy, askedBusy atomic.Bool
	busy.Store(true)
	idle := func(context.Context) (bool, string) {
		if busy.Load() {
			askedBusy.Store(true)
			return false, "its conversation c1 is on a turn"
		}
		return true, ""
	}
	out, _, err := runBuiltin(t, idle, func(run int) {
		write(goodBinary+"# new\n", 0o755)
		// Asked only once the new binary passed its check, which can take a while (a Mac's first exec of a new file).
		waitFor(t, "the manager to ask whether it is idle", askedBusy.Load)
		if restarts.Load() != 0 {
			t.Error("started again while busy")
		}
		busy.Store(false)
	}, nil)
	if err != nil || restarts.Load() != 1 || !strings.Contains(out, "waiting to start again on the new binary: its conversation c1 is on a turn") ||
		!strings.Contains(out, "starting again on the new") {
		t.Fatalf("err %v, restarts %d\n%s", err, restarts.Load(), out)
	}
}

// (b), (c) An exec that fails leaves the manager running the code it has (it runs again in this process), and that
// file is not tried again; another one is.
func TestBuiltinExecFails(t *testing.T) {
	_, write, restarts := newBinaryEnv(t, errors.New("no exec here"))
	release := make(chan struct{})
	out, runs, err := runBuiltin(t, func(context.Context) (bool, string) { return true, "" }, func(run int) {
		switch run {
		case 1:
			write(goodBinary+"# new\n", 0o755)
		case 2: // the old code runs again: the same file is not tried again
			time.Sleep(150 * time.Millisecond)
			if restarts.Load() != 1 {
				t.Errorf("restarts %d", restarts.Load())
			}
			write(goodBinary+"# newer\n", 0o755)
		case 3:
			close(release)
		}
	}, release)
	if err != nil || runs != 3 || restarts.Load() != 2 || strings.Count(out, "could not start again on the new") != 2 ||
		!strings.Contains(out, "going on with this one until it is replaced again") {
		t.Fatalf("err %v, runs %d, restarts %d\n%s", err, runs, restarts.Load(), out)
	}
}

// (c) The file there at start is never started on, whatever it is (one that does not answer is not checked again
// and again); nor is one written over the same bytes the way it was.
func TestBuiltinBinaryAtStartNotTried(t *testing.T) {
	bin, write, restarts := newBinaryEnv(t, nil)
	counter := bin + ".checks"
	write("#!/bin/sh\necho x >> '"+counter+"'\nexit 1\n", 0o755)
	release := make(chan struct{})
	time.AfterFunc(200*time.Millisecond, func() { close(release) })
	out, runs, err := runBuiltin(t, func(context.Context) (bool, string) { return true, "" }, nil, release)
	if b, _ := os.ReadFile(counter); err != nil || runs != 1 || restarts.Load() != 0 || len(b) != 0 || strings.Contains(out, "replaced") {
		t.Fatalf("err %v, runs %d, restarts %d, checks %q\n%s", err, runs, restarts.Load(), b, out)
	}
}

// Stopped while it waits for idle: no restart.
func TestBuiltinStopsWhileWaitingForIdle(t *testing.T) {
	_, write, restarts := newBinaryEnv(t, nil)
	release := make(chan struct{})
	var out syncBuffer
	waiting := func() bool { return strings.Contains(out.String(), "waiting to start again") }
	_, err := runBuiltinTo(t, &out, func(context.Context) (bool, string) { return false, "busy" }, func(int) {
		write(goodBinary+"# new\n", 0o755)
		// Said only once the new binary passed its check, which can take a while (a Mac's first exec of a new file).
		waitFor(t, "the manager to say it waits for idle", waiting)
		close(release)
	}, release)
	if err != nil || restarts.Load() != 0 || !waiting() {
		t.Fatalf("err %v, restarts %d\n%s", err, restarts.Load(), out.String())
	}
}

func TestBuiltinIdleThatHangsDoesNotStartTheNewBinary(t *testing.T) {
	bin, _, restarts := newBinaryEnv(t, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	stuck := make(chan struct{})
	defer close(stuck)
	var out bytes.Buffer
	watch := &binaryWatch{out: &out, path: bin}
	fi, err := os.Stat(bin)
	if err != nil {
		t.Fatal(err)
	}
	reload := testReload(func(context.Context) (func() bool, string) {
		<-stuck
		return func() bool { return true }, ""
	})
	if watch.waitIdle(ctx, fi, func() *ServiceReload { return &reload }) || restarts.Load() != 0 || !strings.Contains(out.String(), "does not answer") {
		t.Fatalf("busy check allowed a restart: %s", out.String())
	}
}

// Even after admission closed, a file changed during shutdown must pass verification
// before exec. A rejected file or the restored predecessor must not trigger another reload.
func TestBuiltinCheckedAgainBeforeExec(t *testing.T) {
	for _, c := range []struct {
		name string
		then func(bin string, write func(string, os.FileMode))
		want string
	}{
		{"stopped running", func(bin string, write func(string, os.FileMode)) {
			write("#!/bin/sh\nexit 3\n", 0o755)
		}, "does not run any more"},
		{"put back", func(bin string, _ func(string, os.FileMode)) {
			if err := os.Rename(bin+".start", bin); err != nil {
				t.Error(err)
			}
		}, "put back"},
	} {
		t.Run(c.name, func(t *testing.T) {
			bin, write, restarts := newBinaryEnv(t, nil)
			if err := os.Link(bin, bin+".start"); err != nil { // keep the start file to put it back
				t.Fatal(err)
			}
			var out bytes.Buffer
			watch := newBinaryWatch(&out)
			write(goodBinary+"# new\n", 0o755)
			c.then(bin, write)
			original := checkBinary
			t.Cleanup(func() { checkBinary = original })
			checkBinary = func(context.Context, string) error {
				if c.name == "put back" {
					t.Error("checked the restored predecessor")
				}
				return errors.New("executable rejected")
			}
			watch.restartOnNew(t.Context(), nil)
			fi, err := os.Stat(bin)
			if err != nil || !sameFile(fi, watch.seen) || restarts.Load() != 0 || !strings.Contains(out.String(), c.want) {
				t.Fatalf("err %v, restarts %d\n%s", err, restarts.Load(), out.String())
			}
		})
	}
}

// After a refused token, it starts again in place only on a file that runs: one that does not (replaced meanwhile)
// leaves it running again on the code it has.
func TestBuiltinRevokedStartsAgainOnlyOnAFileThatRuns(t *testing.T) {
	_, write, restarts := newBinaryEnv(t, nil)
	binaryCheck = time.Hour // the watch out of the way: the revoke's path is the one under test
	defer func(p, r time.Duration, f func(context.Context, *assistant.ManagerConfig) error) {
		revokedPoll, revokedRetry, probeToken = p, r, f
	}(revokedPoll, revokedRetry, probeToken)
	revokedPoll, revokedRetry = 5*time.Millisecond, 10*time.Millisecond
	probeToken = func(context.Context, *assistant.ManagerConfig) error { return nil } // taken again
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	guard := time.AfterFunc(20*time.Second, func() {
		t.Errorf("RunBuiltin did not end")
		cancel()
	})
	defer guard.Stop()
	var runs atomic.Int64
	runAssistant = func(run context.Context, _ update.Build, _ io.Reader, _ MainHooks) error {
		if runs.Add(1) == 1 {
			write("#!/bin/sh\nexit 1\n", 0o755)
			return bus.ErrRevoked
		}
		cancel()
		return nil
	}
	var out syncBuffer
	if err := RunBuiltin(ctx, update.Build{}, &out); err != nil || runs.Load() != 2 || restarts.Load() != 0 ||
		!strings.Contains(out.String(), "running it again here, on the code it has") {
		t.Fatalf("err %v, runs %d, restarts %d\n%s", err, runs.Load(), restarts.Load(), out.String())
	}
}

// The command lines the hub's setup runs are the ones install --builtin parses, through Main's dispatch.
func TestBuiltinSetupCommandLines(t *testing.T) {
	args := managerconf.BuiltinInstallArgs("http://127.0.0.1:1")
	if args[0] != "manager" || args[1] != "install" || !isBuiltin(args[2:]) {
		t.Fatalf("%v", args)
	}
	a, err := parseInstallBuiltin(args[2:], func(k string) string {
		if k == managerconf.BuiltinCodeEnv {
			return " mi_code\n"
		}
		return ""
	}, io.Discard)
	if err != nil || a.check || a.join.hub != "http://127.0.0.1:1" || a.join.code != "mi_code" || !a.codeTaken {
		t.Fatalf("%+v %v", a, err)
	}
	check := managerconf.BuiltinCheckArgs()
	if !isBuiltin(check[2:]) {
		t.Fatalf("%v", check)
	}
	if a, err := parseInstallBuiltin(check[2:], func(string) string { return "mi_code" }, io.Discard); err != nil || !a.check || a.join.code != "" {
		t.Fatalf("%+v %v", a, err)
	}
	if _, err := parseInstallBuiltin([]string{"--builtin", "--check", "--join", "http://x"}, os.Getenv, io.Discard); !errors.Is(err, errUsage) {
		t.Fatalf("--check with --join: %v", err)
	}
}

// --check says whether the service can be installed, changing nothing; the code is read once and not handed on.
func TestInstallBuiltinCheck(t *testing.T) {
	home := isolate(t)
	f := &fakeServices{}
	e, out := f.env(t, "linux")
	if err := cmdInstallBuiltin(context.Background(), e, []string{"--builtin", "--check"}); err != nil || !strings.Contains(out.String(), "can be installed") {
		t.Fatalf("%v\n%s", err, out)
	}
	if fileExists(filepath.Join(home, ".config", "systemd", "user", "persona-manager-assistant.service")) || f.called("systemctl --user restart") {
		t.Fatalf("--check changed things: %v", f.calls)
	}
	e.goos = "windows"
	if err := cmdInstallBuiltin(context.Background(), e, []string{"--builtin", "--check"}); err == nil {
		t.Fatal("--check on windows")
	}
	// The code in the environment: gone once read, so systemctl and launchctl never get it.
	t.Setenv(managerconf.BuiltinCodeEnv, "mi_unknown")
	e.goos, e.getenv = "linux", os.Getenv
	srv, _ := joinCounter(t)
	if err := cmdInstallBuiltin(context.Background(), e, []string{"--builtin", "--join", srv.URL}); !errors.As(err, new(ConfigError)) {
		t.Fatalf("unknown code: %v", err)
	}
	if v, ok := os.LookupEnv(managerconf.BuiltinCodeEnv); ok {
		t.Fatalf("still in the environment: %q", v)
	}
}

// join --builtin without a code takes it from the environment.
func TestJoinBuiltinCodeFromEnvironment(t *testing.T) {
	home := isolate(t)
	srv, trades := joinCounter(t)
	f := &fakeServices{}
	e, out := f.env(t, "linux")
	e.getenv = func(k string) string {
		if k == managerconf.BuiltinCodeEnv {
			return "mi_builtin"
		}
		return ""
	}
	if err := cmdJoin(context.Background(), e, []string{"--builtin", srv.URL}); err != nil || trades() != 1 {
		t.Fatalf("%v, trades %d\n%s", err, trades(), out)
	}
	if b, err := managerconf.ReadBinding(filepath.Join(home, ".persona")); err != nil || b.Token != "jb_builtin" {
		t.Fatalf("binding %+v %v", b, err)
	}
	if err := cmdJoin(context.Background(), e, []string{srv.URL}); !errors.Is(err, errUsage) {
		t.Fatalf("a manager's join without a code: %v", err)
	}
}

// install --builtin on a Mac: bootstrapped when not loaded (tried again when bootstrap fails right after the
// bootout), left alone when loaded and unchanged.
func TestInstallBuiltinLaunchd(t *testing.T) {
	home := isolate(t)
	data := filepath.Join(home, ".persona")
	if err := managerconf.WriteBinding(data, managerconf.Binding{Hub: "http://127.0.0.1:1", Token: "t"}); err != nil {
		t.Fatal(err)
	}
	defer func(w time.Duration) { bootstrapWait = w }(bootstrapWait)
	bootstrapWait = time.Millisecond
	f := &fakeServices{}
	e, out := f.env(t, "darwin")
	run := e.run
	fails := 2
	e.run = func(ctx context.Context, name string, args ...string) (string, error) {
		if name == "launchctl" && args[0] == "bootstrap" && fails > 0 {
			fails--
			f.calls = append(f.calls, "launchctl bootstrap (refused)")
			return "Bootstrap failed: 5: Input/output error", errors.New("exit status 5")
		}
		return run(ctx, name, args...)
	}
	if err := cmdInstallBuiltin(context.Background(), e, []string{"--builtin"}); err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	plist := filepath.Join(home, "Library", "LaunchAgents", managerconf.BuiltinLabel+".plist")
	if !fileExists(plist) || !f.called("launchctl bootstrap gui/501 "+plist) || fails != 0 || !strings.Contains(out.String(), "started") {
		t.Fatalf("calls %v\n%s", f.calls, out)
	}
	f.calls, f.active = nil, true
	out.Reset()
	if err := cmdInstallBuiltin(context.Background(), e, []string{"--builtin"}); err != nil {
		t.Fatal(err)
	}
	if f.called("launchctl bootstrap") || f.called("launchctl kickstart") || f.called("launchctl bootout") || !strings.Contains(out.String(), "left as it was") {
		t.Fatalf("calls %v\n%s", f.calls, out)
	}
}

// BindBuiltin (a container's supervisor): a binding the hub takes stays and no code is asked for; not bound, or
// refused, a code is asked for and traded; a code that cannot be had is the error.
func TestBindBuiltin(t *testing.T) {
	home := isolate(t)
	data := filepath.Join(home, ".persona")
	srv, trades := joinCounter(t)
	defer func(f func(context.Context, *assistant.ManagerConfig) error) { probeToken = f }(probeToken)
	taken := true
	probeToken = func(context.Context, *assistant.ManagerConfig) error {
		if taken {
			return nil
		}
		return bus.ErrRevoked
	}
	asked := 0
	code := func(context.Context) (string, error) { asked++; return "mi_builtin", nil }
	if traded, err := BindBuiltin(context.Background(), data, srv.URL, code); err != nil || !traded || asked != 1 || trades() != 1 {
		t.Fatalf("not bound: traded %v, err %v, asked %d, trades %d", traded, err, asked, trades())
	}
	if traded, err := BindBuiltin(context.Background(), data, srv.URL, code); err != nil || traded || asked != 1 || trades() != 1 {
		t.Fatalf("bound: traded %v, err %v, asked %d", traded, err, asked)
	}
	taken = false
	if traded, err := BindBuiltin(context.Background(), data, srv.URL, code); err != nil || !traded || asked != 2 || trades() != 2 {
		t.Fatalf("refused: traded %v, err %v, asked %d", traded, err, asked)
	}
	none := errors.New("no database")
	if _, err := BindBuiltin(context.Background(), data, srv.URL, func(context.Context) (string, error) { return "", none }); !errors.Is(err, none) {
		t.Fatalf("no code: %v", err)
	}
}

func TestSourceManagerHandoverHoldsOnlyFreshIdle(t *testing.T) {
	for _, mode := range []string{"busy", "stale", "idle", "rejoin"} {
		t.Run(mode, func(t *testing.T) {
			server, client := net.Pipe()
			defer client.Close()
			idle := func(context.Context) (func() bool, string) {
				if mode == "busy" {
					return nil, "temporary node busy"
				}
				return func() bool { return mode != "stale" }, ""
			}
			var resumed, rejoined bool
			var preparations, releases int
			probe := ServiceReload{Check: idle, PauseTools: func() func() {
				preparations++
				return func() { releases++ }
			}}
			done := make(chan struct{})
			go func() {
				defer close(done)
				handleHandover(t.Context(), server, "child", probe, func() { resumed = true }, func() { rejoined = true })
			}()
			op := "reserve"
			if mode == "rejoin" {
				op = "rejoin"
			}
			if err := json.NewEncoder(client).Encode(map[string]any{"op": op, "parent": os.Getppid()}); err != nil {
				t.Fatal(err)
			}
			var reply struct{ OK bool }
			if err := json.NewDecoder(client).Decode(&reply); err != nil {
				t.Fatal(err)
			}
			if reply.OK != (mode == "idle" || mode == "rejoin") {
				t.Fatalf("unexpected readiness: %v", reply)
			}
			client.Close()
			<-done
			if preparations != 1 || releases != 1 {
				t.Fatalf("preparations=%d releases=%d", preparations, releases)
			}
			if resumed != (mode == "idle") || rejoined != (mode == "rejoin") {
				t.Fatalf("resumed=%t rejoined=%t", resumed, rejoined)
			}
		})
	}
}

func TestLateManagerProbeCannotKeepOrReacquirePreparation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		path := filepath.Join(t.TempDir(), "candidate")
		if err := os.WriteFile(path, []byte("verified"), 0700); err != nil {
			t.Fatal(err)
		}
		fi, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		w := &binaryWatch{path: path, out: io.Discard}
		release := make(chan struct{})
		var held, committed atomic.Bool
		probe := ServiceReload{
			PauseTools: func() func() { held.Store(true); return func() { held.Store(false) } },
			Check: func(context.Context) (func() bool, string) {
				<-release
				return func() bool { committed.Store(true); return true }, ""
			},
		}
		watched := make(chan bool, 1)
		go func() { watched <- w.waitIdle(t.Context(), fi, func() *ServiceReload { return &probe }) }()
		synctest.Wait()
		if !held.Load() {
			t.Fatal("no preparation")
		}
		if err := os.Remove(path); err != nil {
			t.Fatal(err)
		}
		if <-watched || held.Load() {
			t.Fatal("withdrawal waited for the late probe")
		}
		close(release)
		synctest.Wait()
		if held.Load() || committed.Load() {
			t.Fatal("late probe took back admission")
		}
	})
}
