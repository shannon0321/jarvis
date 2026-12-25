package manager

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant"
	"github.com/shannon0321/jarvis/server/internal/bus"
	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/update"
)

// joinHub answers POST /api/v1/bus/join like the hub: code "mi_good" once, for manager m-0a1b2c.
type joinHub struct{ trades atomic.Int32 }

func (j *joinHub) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost || r.URL.Path != bus.JoinPath {
		http.NotFound(w, r)
		return
	}
	var req struct{ Code string }
	_ = json.NewDecoder(r.Body).Decode(&req)
	if req.Code != "mi_good" || j.trades.Add(1) > 1 {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"code":"bad_install_code"}`))
		return
	}
	_ = json.NewEncoder(w).Encode(map[string]string{"id": "m-0a1b2c", "name": "工作", "token": "jb_secret", "hub_id": "h1"})
}

func isolate(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PERSONA_HOME", filepath.Join(home, ".persona"))
	t.Setenv("PERSONA_HOME", filepath.Join(home, ".persona"))
	t.Setenv("PERSONA_DATABASE_URL", "")
	t.Setenv("PERSONA_LANG", "zh-Hans") // legacy output goldens are explicitly Chinese
	return home
}

// The code is traded once for manager.json in the default directory; without Docker for its database and no
// --database-path nothing is traded (the code works once); a code the hub does not take says so.
func TestJoin(t *testing.T) {
	home := isolate(t)
	j := &joinHub{}
	srv := httptest.NewServer(j)
	defer srv.Close()
	ctx := context.Background()
	dir, c, err := Join(ctx, JoinOptions{Hub: srv.URL + "/", Code: " mi_good "})
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(home, ".persona", "managers", "m-0a1b2c"); dir != want {
		t.Fatalf("dir %s, want %s", dir, want)
	}
	got, err := assistant.ReadManagerConfig(dir)
	if err != nil || *got != *c || got.Token != "jb_secret" || got.Hub != srv.URL || got.HubID != "h1" || got.DatabaseURL != "" {
		t.Fatalf("manager.json %+v %v", got, err)
	}
	if _, _, err := Join(ctx, JoinOptions{Hub: srv.URL, Code: "mi_good"}); err == nil || !strings.Contains(err.Error(), "用过") {
		t.Fatalf("second trade: %v", err)
	}
	if _, _, err := Join(ctx, JoinOptions{Hub: "[fd00::20]:18660", Code: "mi_good"}); err == nil {
		t.Fatal("hub without a scheme")
	}
	if _, _, err := Join(ctx, JoinOptions{Hub: srv.URL, Code: "mi_x", DatabasePath: "relative.sqlite"}); err == nil {
		t.Fatal("a relative database path")
	}

	// Into a directory of its own with its own database; a directory that is another manager's is left alone.
	j.trades.Store(0)
	other := filepath.Join(t.TempDir(), "mgr")
	if err := assistant.WriteManagerConfig(other, assistant.ManagerConfig{ID: "m-ffffff", Hub: srv.URL, Token: "jb_other"}); err != nil {
		t.Fatal(err)
	}
	own := filepath.Join(t.TempDir(), "manager.sqlite")
	dir2, _, err := Join(ctx, JoinOptions{Hub: srv.URL, Code: "mi_good", Dir: other, DatabasePath: own})
	if err != nil {
		t.Fatal(err)
	}
	if dir2 == other {
		t.Fatal("overwrote another manager's directory")
	}
	if kept, _ := assistant.ReadManagerConfig(other); kept == nil || kept.ID != "m-ffffff" {
		t.Fatalf("other manager's config: %+v", kept)
	}
	if c2, _ := assistant.ReadManagerConfig(dir2); c2 == nil || c2.DatabasePath != own {
		t.Fatalf("own database not kept: %+v", c2)
	}
}

// Invalid database paths are refused before redeeming single-use codes.
func TestInvalidDatabasePathSpendsNoCode(t *testing.T) {
	isolate(t)
	j := &joinHub{}
	srv := httptest.NewServer(j)
	defer srv.Close()
	var ce ConfigError
	_, _, err := Join(t.Context(), JoinOptions{Hub: srv.URL, Code: "mi_good", DatabasePath: "relative.sqlite"})
	if !errors.As(err, &ce) || j.trades.Load() != 0 {
		t.Fatalf("invalid path: %v, %d trades", err, j.trades.Load())
	}
}

// `manager join` prints where it is and what is next; run --join skips the join once manager.json is there.
func TestJoinCommandAndArgs(t *testing.T) {
	isolate(t)
	srv := httptest.NewServer(&joinHub{})
	defer srv.Close()
	dir := filepath.Join(t.TempDir(), "m")
	var out bytes.Buffer
	err := Main(context.Background(), update.Build{}, []string{"join", srv.URL, "mi_good", "--dir", dir,
		"--database-path", filepath.Join(t.TempDir(), "manager.sqlite")}, &out)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "m-0a1b2c") || !strings.Contains(out.String(), "manager install --dir") || strings.Contains(out.String(), "jb_secret") {
		t.Fatalf("output: %s", out.String())
	}
	for _, args := range [][]string{{"join", srv.URL}, {"run", "extra"}, {"run", "--join", srv.URL}, {"nope"}, nil} {
		if err := Main(context.Background(), update.Build{}, args, &out); err != errUsage {
			t.Errorf("%q: %v", args, err)
		}
	}
}

// The service units run `manager run --dir` from the right binary, quoted; a configuration mistake (exit 2) is not
// restarted.
func TestServiceFiles(t *testing.T) {
	unit := serviceUnit("m-0a1b2c", "/opt/my bin/personad", "/home/u/.persona/managers/m-0a1b2c")
	for _, want := range []string{`ExecStart="/opt/my bin/personad" manager run --dir "/home/u/.persona/managers/m-0a1b2c"`,
		"Restart=always", "RestartPreventExitStatus=2", `Environment="PERSONA_ASSISTANT_DEPLOY=service"`, "WantedBy=default.target"} {
		if !strings.Contains(unit, want) {
			t.Errorf("unit lacks %q:\n%s", want, unit)
		}
	}
	plist := servicePlist("m-0a1b2c", "/opt/personad", "/Users/u/a&b", "/Users/u")
	for _, want := range []string{"<string>com.persona.manager.m-0a1b2c</string>", "<string>manager</string><string>run</string><string>--dir</string><string>/Users/u/a&amp;b</string>",
		"<key>KeepAlive</key><true/>", "/Users/u/a&amp;b/manager.log"} {
		if !strings.Contains(plist, want) {
			t.Errorf("plist lacks %q:\n%s", want, plist)
		}
	}
}

// checkReplaced: the service file at path was replaced in one step (a new file renamed over it), not rewritten in
// place: old, opened on it before, still reads had; path is the new text, with want in it, mode 0644; no temporary
// file is left beside it.
func checkReplaced(t *testing.T, path string, old *os.File, had []byte, want string) {
	t.Helper()
	if got, err := io.ReadAll(old); err != nil || string(got) != string(had) {
		t.Fatalf("the file opened before reads %q (%v), want what it had: written in place, not replaced", got, err)
	}
	now, err := os.ReadFile(path)
	if err != nil || string(now) == string(had) || !strings.Contains(string(now), want) {
		t.Fatalf("%s now: %s %v, want %q in it", path, now, err, want)
	}
	if st, err := os.Stat(path); err != nil || st.Mode().Perm() != 0o644 {
		t.Fatalf("%s: %v %v, want mode 0644", path, st, err)
	}
	names, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range names {
		if strings.Contains(n.Name(), ".tmp-") {
			t.Fatalf("temporary file left: %s", n.Name())
		}
	}
}

// install writes the unit (or plist) in one step: installed again with another binary, the file is replaced, never
// cut short in place, so a crash mid-write cannot leave systemd or launchd a broken one. A former name that links to
// the file keeps linking to it (the file it names is replaced, not the link).
func TestInstallReplacesTheServiceFile(t *testing.T) {
	for _, c := range []struct {
		name, goos string
		linked     bool
	}{{"systemd", "linux", false}, {"launchd", "darwin", false}, {"systemd through the former name", "linux", true}} {
		t.Run(c.name, func(t *testing.T) {
			home := isolate(t)
			const id = "m-0a1b2c"
			dir := filepath.Join(home, ".persona", "managers", id)
			if err := assistant.WriteManagerConfig(dir, assistant.ManagerConfig{ID: id, Name: "work", Hub: "http://[fd00::20]:18660", Token: "t"}); err != nil {
				t.Fatal(err)
			}
			bin := "/opt/personad"
			e := &env{stdout: io.Discard, goos: c.goos, home: home, exe: func() (string, error) { return bin, nil },
				look:   func(name string) (string, error) { return "/usr/bin/" + name, nil },
				getenv: func(string) string { return "" },
				run:    func(context.Context, string, ...string) (string, error) { return "active\n", nil }}
			path := func() string {
				if c.goos == "darwin" {
					return e.plistPath(id)
				}
				return e.unitPath(id)
			}
			if err := cmdInstall(context.Background(), e, nil); err != nil {
				t.Fatal(err)
			}
			file := path()
			legacy := filepath.Join(filepath.Dir(file), compat.LegacyManagerUnit(id))
			if c.linked {
				if err := os.Symlink(filepath.Base(file), legacy); err != nil {
					t.Fatal(err)
				}
				if path() != legacy {
					t.Fatalf("install writes %s, want the former name %s", path(), legacy)
				}
			}
			old, err := os.Open(file)
			if err != nil {
				t.Fatal(err)
			}
			defer old.Close()
			had, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}

			bin = "/opt/new/personad"
			if err := cmdInstall(context.Background(), e, nil); err != nil {
				t.Fatal(err)
			}
			checkReplaced(t, file, old, had, bin)
			if !c.linked {
				return
			}
			if st, err := os.Lstat(legacy); err != nil || st.Mode()&os.ModeSymlink == 0 {
				t.Fatalf("the former name is no longer a link: %v %v", st, err)
			}
			if err := e.checkCompatibleService(id); err != nil {
				t.Fatalf("the two names are two files now: %v", err)
			}
		})
	}
}

// install writes the user unit and enables and restarts it; uninstall takes it away and keeps the directory.
func TestInstallSystemd(t *testing.T) {
	home := isolate(t)
	dir := filepath.Join(home, ".persona", "managers", "m-0a1b2c")
	if err := assistant.WriteManagerConfig(dir, assistant.ManagerConfig{ID: "m-0a1b2c", Name: "工作", Hub: "http://[fd00::20]:18660", Token: "t"}); err != nil {
		t.Fatal(err)
	}
	var calls []string
	var out bytes.Buffer
	e := &env{stdout: &out, goos: "linux", home: home, exe: func() (string, error) { return "/opt/personad", nil },
		look:   func(name string) (string, error) { return "/usr/bin/" + name, nil },
		getenv: func(string) string { return "" },
		run: func(_ context.Context, name string, args ...string) (string, error) {
			calls = append(calls, name+" "+strings.Join(args, " "))
			return "active\n", nil
		}}
	if err := cmdInstall(context.Background(), e, nil); err != nil { // the only manager: no --dir needed
		t.Fatal(err)
	}
	c, _ := assistant.ReadManagerConfig(dir)
	path := filepath.Join(dir, "db", "manager.sqlite")
	if c.DatabaseURL != "" || !strings.Contains(out.String(), path) {
		t.Fatalf("its database: %s", out.String())
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
	unit := filepath.Join(home, ".config", "systemd", "user", "persona-manager-m-0a1b2c.service")
	b, err := os.ReadFile(unit)
	if err != nil || !strings.Contains(string(b), `"/opt/personad" manager run --dir "`+dir+`"`) {
		t.Fatalf("unit %s %v", b, err)
	}
	if got := strings.Join(calls, "; "); !strings.Contains(got, "systemctl --user enable persona-manager-m-0a1b2c.service") ||
		!strings.Contains(got, "systemctl --user restart persona-manager-m-0a1b2c.service") {
		t.Fatalf("calls: %s", got)
	}
	out.Reset()
	if err := cmdStatus(context.Background(), e, nil); err != nil || !strings.Contains(out.String(), "persona-manager-m-0a1b2c.service active") ||
		!strings.Contains(out.String(), path) {
		t.Fatalf("status %v: %s", err, out.String())
	}
	out.Reset()
	if err := cmdUninstall(context.Background(), e, []string{"--dir", dir}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(unit); !os.IsNotExist(err) {
		t.Fatal("unit still there")
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal("uninstall removed the database", err)
	}
	if err := cmdInstall(context.Background(), e, []string{"--dir", dir}); err != nil {
		t.Fatal(err)
	}

	e.look = func(name string) (string, error) {
		if name == "systemctl" {
			return "", os.ErrNotExist
		}
		return "/usr/bin/" + name, nil
	}
	if err := cmdInstall(context.Background(), e, []string{"--dir", dir}); err == nil || !strings.Contains(err.Error(), "manager run --dir") {
		t.Fatalf("without systemd: %v", err)
	}
}

// install on a Mac boots the agent out and bootstraps it again; a bootstrap refused right after the bootout
// (5: Input/output error) is tried again instead of leaving the manager unloaded.
func TestInstallLaunchdRetriesBootstrap(t *testing.T) {
	home := isolate(t)
	dir := filepath.Join(home, ".persona", "managers", "m-0a1b2c")
	if err := assistant.WriteManagerConfig(dir, assistant.ManagerConfig{ID: "m-0a1b2c", Name: "Work", Hub: "http://[fd00::20]:18660", Token: "t"}); err != nil {
		t.Fatal(err)
	}
	defer func(w time.Duration) { bootstrapWait = w }(bootstrapWait)
	bootstrapWait = time.Millisecond
	var calls []string
	var out bytes.Buffer
	fails := 1
	e := &env{stdout: &out, goos: "darwin", uid: 501, home: home, exe: func() (string, error) { return "/opt/personad", nil },
		look:   func(name string) (string, error) { return "/usr/bin/" + name, nil },
		getenv: func(string) string { return "" },
		run: func(_ context.Context, name string, args ...string) (string, error) {
			calls = append(calls, name+" "+strings.Join(args, " "))
			if name == "launchctl" && args[0] == "bootstrap" && fails > 0 {
				fails--
				return "Bootstrap failed: 5: Input/output error", errors.New("exit status 5")
			}
			return "", nil
		}}
	if err := cmdInstall(context.Background(), e, []string{"--dir", dir}); err != nil {
		t.Fatalf("%v\ncalls: %s", err, strings.Join(calls, "; "))
	}
	plist := filepath.Join(home, "Library", "LaunchAgents", "com.persona.manager.m-0a1b2c.plist")
	bootstraps := 0
	for _, c := range calls {
		if strings.HasPrefix(c, "launchctl bootstrap ") {
			bootstraps++
			if c != "launchctl bootstrap gui/501 "+plist {
				t.Fatalf("bootstrap call %q", c)
			}
		}
	}
	if bootstraps != 2 || !fileExists(plist) || !strings.Contains(out.String(), "com.persona.manager.m-0a1b2c") {
		t.Fatalf("%d bootstraps, calls: %s\n%s", bootstraps, strings.Join(calls, "; "), out.String())
	}
}

// An http:// hub on the public internet is refused before the code is traded (the token would cross it in the
// clear) unless --allow-plaintext; a code the hub doesn't take is a configuration error (exit 2), so a container's
// restart doesn't loop on it.
func TestJoinPlaintextAndBadCode(t *testing.T) {
	isolate(t)
	j := &joinHub{}
	srv := httptest.NewServer(j)
	defer srv.Close()
	own := filepath.Join(t.TempDir(), "manager.sqlite")
	public := func(context.Context, string) bool { return true }
	var ce ConfigError
	_, _, err := Join(context.Background(), JoinOptions{Hub: srv.URL, Code: "mi_good", DatabasePath: own, PublicHost: public})
	if !errors.As(err, &ce) || !strings.Contains(err.Error(), "--allow-plaintext") || j.trades.Load() != 0 {
		t.Fatalf("public plaintext: %v (%d trades)", err, j.trades.Load())
	}
	if _, _, err := Join(context.Background(), JoinOptions{Hub: srv.URL, Code: "mi_good", DatabasePath: own, PublicHost: public,
		AllowPlaintext: true}); err != nil {
		t.Fatalf("with --allow-plaintext: %v", err)
	}
	if _, _, err := Join(context.Background(), JoinOptions{Hub: srv.URL, Code: "mi_good", DatabasePath: own}); !errors.As(err, &ce) {
		t.Fatalf("a used code: %v", err)
	}
}

func TestPublicHost(t *testing.T) {
	ctx := context.Background()
	// The private IPv4 ranges are built, not written: no private address in the repository's text.
	v4 := func(a, b, c, d byte) string { return netip.AddrFrom4([4]byte{a, b, c, d}).String() }
	for host, want := range map[string]bool{"203.0.113.9": false, "8.8.8.8": true, "2001:4860:4860::8888": true,
		"127.0.0.1": false, "::1": false, v4(192, 168, 1, 2): false, v4(10, 0, 0, 1): false, v4(100, 64, 1, 1): false,
		"fd00::20": false, "fe80::1": false, "localhost": false, "nas.local": false, "nas": false,
		// NAT64: as the IPv4 address in it.
		"64:ff9b::808:808": true, "64:ff9b::" + v4(10, 0, 0, 1): false, "64:ff9b::" + v4(192, 168, 1, 2): false,
		"64:ff9b:1::808:808": true, "64:ff9b:1::" + v4(100, 64, 1, 1): false, "64:ff9b::7f00:1": false,
		// The local-use /48 itself: the IPv4 address in bytes 6, 7, 9 and 10 (RFC 6052).
		"64:ff9b:1:808:8:800::": true, nat64At48(10, 0, 0, 1): false, nat64At48(192, 168, 1, 2): false,
		nat64At48(127, 0, 0, 1): false, nat64At48(8, 8, 8, 8): true,
		// A longer prefix inside it (here a /64, the IPv4 address in bytes 9 to 12): its length unknown, public.
		"64:ff9b:1:0:8:808:800:0": true, nat64At64(10, 0, 0, 1): true} {
		if got := publicHost(ctx, host); got != want {
			t.Errorf("%s: %v", host, got)
		}
	}
}

// nat64At48 is IPv4 address a.b.c.d in NAT64 prefix 64:ff9b:1::/48 (RFC 6052, section 2.2).
func nat64At48(a, b, c, d byte) string {
	return netip.AddrFrom16([16]byte{0, 0x64, 0xff, 0x9b, 0, 1, a, b, 0, c, d}).String()
}

// nat64At64 is a.b.c.d in the NAT64 prefix 64:ff9b:1::/64.
func nat64At64(a, b, c, d byte) string {
	return netip.AddrFrom16([16]byte{0, 0x64, 0xff, 0x9b, 0, 1, 0, 0, 0, a, b, c, d}).String()
}

// Only the hub's own refusal of a plaintext join (403 tls_required) is a configuration error; any other 403 (a
// proxy's, say) is a plain one.
func TestJoinForbidden(t *testing.T) {
	isolate(t)
	var body atomic.Value
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(body.Load().(string)))
	}))
	defer srv.Close()
	own := filepath.Join(t.TempDir(), "manager.sqlite")
	var ce ConfigError
	body.Store(`{"error":"TLS is required for public requests","code":"tls_required"}`)
	_, _, err := Join(context.Background(), JoinOptions{Hub: srv.URL, Code: "mi_good", DatabasePath: own})
	if !errors.As(err, &ce) || !strings.Contains(err.Error(), "https") {
		t.Fatalf("tls_required: %v", err)
	}
	for _, b := range []string{`{"error":"blocked by policy","code":"forbidden"}`, "<html>forbidden</html>"} {
		body.Store(b)
		_, _, err := Join(context.Background(), JoinOptions{Hub: srv.URL, Code: "mi_good", DatabasePath: own})
		if err == nil || errors.As(err, &ce) || !strings.Contains(err.Error(), "403") || strings.Contains(err.Error(), "明文") {
			t.Fatalf("%s: %v", b, err)
		}
	}
}

// A code the hub refuses (used, expired) makes run --join wait instead of exiting (a container's restart would
// try it again and again): one line says what to do, and once a join by hand writes manager.json it goes on.
func TestRunJoinWaitsOnARefusedCode(t *testing.T) {
	isolate(t)
	t.Setenv("PATH", t.TempDir()) // no docker
	j := &joinHub{}
	srv := httptest.NewServer(j)
	defer srv.Close()
	old := revokedPoll
	revokedPoll = 10 * time.Millisecond
	t.Cleanup(func() { revokedPoll = old })
	dir := filepath.Join(t.TempDir(), "m")
	own := filepath.Join(t.TempDir(), "manager.sqlite")
	out := &lockedBuffer{}
	done := make(chan error, 1)
	go func() {
		done <- Main(context.Background(), update.Build{}, []string{"run", "--dir", dir, "--join", srv.URL, "mi_used", "--database-path", own}, out)
	}()
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(out.String(), "manager join") {
		select {
		case err := <-done:
			t.Fatalf("run --join exited on a refused code: %v %q", err, out.String())
		default:
		}
		if time.Now().After(deadline) {
			t.Fatalf("no line about the refused code: %q", out.String())
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !strings.Contains(out.String(), "--dir "+dir) || strings.Count(out.String(), "\n") != 1 {
		t.Fatalf("the waiting line: %q", out.String())
	}
	// manager.json appears (a join by hand): it goes on to run the manager in it, which here stops at once on the
	// unmigrated database marked in this manager.json.
	if err := assistant.WriteManagerConfig(dir, assistant.ManagerConfig{ID: "m-0a1b2c", Name: "工作", Hub: srv.URL, Token: "jb_secret", DatabaseURL: "postgres://owner@example.com/old"}); err != nil {
		t.Fatal(err)
	}
	var ce ConfigError
	select {
	case err := <-done:
		if !errors.As(err, &ce) {
			t.Fatalf("after manager.json: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("still waiting after manager.json was written")
	}
	if !strings.Contains(out.String(), "有了 manager.json") {
		t.Fatalf("output: %q", out.String())
	}
}

// Without --dir, a refused code is the configuration error (exit 2): there is no directory to wait on, and waiting
// for "the one manager of this computer" would run another manager's directory when there is exactly one.
func TestRunJoinWithoutDirDoesNotTakeAnotherManager(t *testing.T) {
	isolate(t)
	t.Setenv("PATH", t.TempDir()) // no docker
	j := &joinHub{}
	srv := httptest.NewServer(j)
	defer srv.Close()
	old := revokedPoll
	revokedPoll = 10 * time.Millisecond
	t.Cleanup(func() { revokedPoll = old })
	other := filepath.Join(managersRoot(), "m-0d0d0d")
	if err := assistant.WriteManagerConfig(other, assistant.ManagerConfig{ID: "m-0d0d0d", Name: "别的", Hub: srv.URL, Token: "jb_other"}); err != nil {
		t.Fatal(err)
	}
	own := filepath.Join(t.TempDir(), "manager.sqlite")
	out := &lockedBuffer{}
	done := make(chan error, 1)
	go func() {
		done <- Main(context.Background(), update.Build{}, []string{"run", "--join", srv.URL, "mi_used", "--database-path", own}, out)
	}()
	var ce ConfigError
	select {
	case err := <-done:
		if !errors.As(err, &ce) || !strings.Contains(err.Error(), "安装码") {
			t.Fatalf("run --join without --dir: %v %q", err, out.String())
		}
	case <-time.After(5 * time.Second):
		t.Fatalf("still running: %q", out.String())
	}
	if strings.Contains(out.String(), other) || strings.Contains(out.String(), "manager.json") {
		t.Fatalf("took up the other manager: %q", out.String())
	}
}

// lockedBuffer is a bytes.Buffer safe to write from one goroutine and read from another.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}
func (l *lockedBuffer) String() string { l.mu.Lock(); defer l.mu.Unlock(); return l.b.String() }

// A manager whose token was refused waits for a new one in manager.json, and tries the same token again after
// revokedRetry with none.
func TestWaitNewToken(t *testing.T) {
	defer func(p time.Duration) { revokedPoll = p }(revokedPoll)
	revokedPoll = 10 * time.Millisecond
	dir := t.TempDir()
	c := assistant.ManagerConfig{ID: "m-0a1b2c", Hub: "http://[fd00::20]:18660", Token: "jb_old"}
	if err := assistant.WriteManagerConfig(dir, c); err != nil {
		t.Fatal(err)
	}
	if renewed, err := waitNewToken(context.Background(), dir, &c, 50*time.Millisecond); renewed || err != nil {
		t.Fatalf("no new token: %v %v", renewed, err)
	}
	go func() {
		time.Sleep(30 * time.Millisecond)
		n := c
		n.Token = "jb_new"
		_ = assistant.WriteManagerConfig(dir, n)
	}()
	if renewed, err := waitNewToken(context.Background(), dir, &c, 5*time.Second); !renewed || err != nil {
		t.Fatalf("new token: %v %v", renewed, err)
	}
}

// A database the user gave is used as it is: no docker, and uninstall leaves it alone.
func TestGivenDatabaseIsLeftAlone(t *testing.T) {
	dir := t.TempDir()
	given := filepath.Join(t.TempDir(), "manager.sqlite")
	c := &assistant.ManagerConfig{DatabasePath: given}
	if path, err := initializeDatabase(t.Context(), dir, c); err != nil || path != given {
		t.Fatalf("explicit path: %s %v", path, err)
	}
	if _, err := os.Stat(given); err != nil {
		t.Fatal(err)
	}
}

// Without Docker, and none given: a configuration error (exit 2) saying what to do.
func TestRejoinKeepsTheDatabasePath(t *testing.T) {
	isolate(t)
	dir := t.TempDir()
	srv := httptest.NewServer(&joinHub{})
	defer srv.Close()
	old := assistant.ManagerConfig{ID: "m-0a1b2c", Hub: srv.URL, Token: "previous", DatabasePath: filepath.Join(dir, "manager.sqlite")}
	if err := assistant.WriteManagerConfig(dir, old); err != nil {
		t.Fatal(err)
	}
	_, config, err := Join(t.Context(), JoinOptions{Hub: srv.URL, Code: "mi_good", Dir: dir})
	if err != nil || config.Token != "jb_secret" || config.DatabasePath != old.DatabasePath {
		t.Fatalf("rejoin: %+v %v", config, err)
	}
}

// When its container and volume are both gone, the run says the database it makes is a new, empty one; status tells
// docker not running apart from a container that is gone.
// --dir with a manager.json that is a link to nothing (a volume not mounted yet): refused before the code is traded,
// which a write after it would have spent for nothing.
func TestJoinRefusesADanglingManagerJSONFirst(t *testing.T) {
	isolate(t)
	j := &joinHub{}
	srv := httptest.NewServer(j)
	defer srv.Close()
	dir := t.TempDir()
	if err := os.Symlink(filepath.Join(dir, "not-mounted", "manager.json"), filepath.Join(dir, "manager.json")); err != nil {
		t.Fatal(err)
	}
	var ce ConfigError
	_, _, err := Join(context.Background(), JoinOptions{Hub: srv.URL, Code: "mi_good", Dir: dir})
	if !errors.As(err, &ce) || j.trades.Load() != 0 {
		t.Fatalf("dangling manager.json: %v, %d trades", err, j.trades.Load())
	}
}
