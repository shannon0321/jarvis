//go:build unix

package hubedge

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptrace"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/testhome"
)

// The test binary doubles as the hub: run by the edge under one of these names (a symlink to it), it is a slot.
//
//	v1, v2         serve; GET / answers "<name> <slot> <remote> <local>"; /crash exits 1; /switch?to=&expect=&kind= asks
//	               the edge to switch (the answer says how that went); /stream pauses after its first chunk at a test gate
//	               and ends it with "end <name> <slot>". Their standby says Overlap (no migration).
//	m2             v2 with a migration: its standby does not say Overlap
//	m3             the same, and its migration lasts until the test ends it (envTestMigration); POST /op keeps its body
//	bad-standby    exits before it says standby
//	bad-activate   says standby, then fails when activated
//
// Drained, a slot closes its listener, says drained and lets its requests finish; released, it gives them 2 s.
const envTestPort = "HUBEDGE_TEST_PORT"
const envTestMigration = "HUBEDGE_TEST_MIGRATION" // the directory m3 and its test meet in
const envTestOrder = "HUBEDGE_TEST_ORDER"         // a file each slot appends "activate <name>" and "exit <name>" to

func TestMain(m *testing.M) {
	if os.Getenv(EnvSlot) != "" {
		os.Exit(fakeSlot(filepath.Base(os.Args[0])))
	}
	os.Exit(m.Run())
}

func fakeSlot(name string) int {
	s, err := FromEnv()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 2
	}
	build := int64(0)
	if n, err := strconv.Atoi(strings.TrimLeft(name, "vm")); err == nil {
		build = int64(n)
	}
	s.Hello(name, build)
	if name == "bad-standby" {
		return 1
	}
	if s.Standby {
		if err := s.StandbyReady(context.Background(), strings.HasPrefix(name, "v")); err != nil {
			return 0
		}
	}
	note(name, "activate")
	defer note(name, "exit")
	if name == "bad-activate" {
		s.Failed("cannot migrate")
		return 1
	}
	migration := os.Getenv(envTestMigration)
	if name == "m3" {
		if err := os.WriteFile(filepath.Join(migration, "began"), nil, 0o600); err != nil || !appears(filepath.Join(migration, "end")) {
			return 2
		}
	}
	ln, err := s.Listen("127.0.0.1:" + os.Getenv(envTestPort))
	if err != nil {
		s.Failed(err.Error())
		return 1
	}
	srv := &http.Server{ConnContext: func(ctx context.Context, c net.Conn) context.Context {
		return context.WithValue(ctx, localKey{}, c.LocalAddr().String())
	}}
	streamCtx, stopStreams := context.WithCancel(context.Background())
	defer stopStreams()
	srv.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/op":
			if name != "m3" || r.Method != http.MethodPost {
				http.Error(w, "not the migrated slot", http.StatusConflict)
				return
			}
			body, err := io.ReadAll(r.Body)
			if err != nil {
				http.Error(w, "request body", http.StatusBadRequest)
				return
			}
			f, err := os.OpenFile(filepath.Join(migration, "op"), os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o600)
			if err != nil {
				http.Error(w, "operation processed twice", http.StatusConflict)
				return
			}
			_, err = f.Write(body)
			closeErr := f.Close()
			if err != nil || closeErr != nil {
				http.Error(w, "failed to persist operation", http.StatusInternalServerError)
				return
			}
			w.WriteHeader(http.StatusCreated)
			return
		case "/crash":
			os.Exit(1)
		case "/switch":
			q := r.URL.Query()
			expect, _ := strconv.ParseInt(q.Get("expect"), 10, 64)
			err := s.Switch(context.Background(), q.Get("to"), "", q.Get("kind"), expect)
			fmt.Fprintf(w, "switch: %v", err)
			return
		case "/confirm":
			s.Confirmed()
		case "/stream":
			q := r.URL.Query()
			chunks, _ := strconv.Atoi(q.Get("chunks"))
			fmt.Fprint(w, "chunk 0\n")
			if err := http.NewResponseController(w).Flush(); err != nil {
				return
			}
			ctx, cancel := context.WithCancel(streamCtx)
			defer cancel()
			defer context.AfterFunc(r.Context(), cancel)()
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, q.Get("gate"), nil)
			if err != nil {
				return
			}
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				return
			}
			resp.Body.Close()
			for i := 1; i < chunks; i++ {
				fmt.Fprintf(w, "chunk %d\n", i)
			}
			fmt.Fprintf(w, "end %s %s", name, s.Name)
			return
		}
		fmt.Fprintf(w, "%s %s %s %s", name, s.Name, r.RemoteAddr, r.Context().Value(localKey{}))
	})
	go func() { _ = srv.Serve(ln) }()
	s.Ready()
	<-s.Released()
	within := 2 * time.Second
	if s.Draining() {
		_ = ln.Close() // nothing new comes here now; what is in flight goes on
		s.Drained()
		within = DrainWait
	} else {
		stopStreams()
	}
	ctx, cancel := context.WithTimeout(context.Background(), within)
	defer cancel()
	_ = srv.Shutdown(ctx)
	return 0
}

// appears waits for a file the other side of a test writes.
func appears(path string) bool {
	for deadline := time.Now().Add(7 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if _, err := os.Stat(path); err == nil {
			return true
		}
	}
	return false
}

// note appends "<what> <name>" to the order file, when the test keeps one.
func note(name, what string) {
	if path := os.Getenv(envTestOrder); path != "" {
		if f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600); err == nil {
			fmt.Fprintf(f, "%s %s\n", what, name)
			_ = f.Close()
		}
	}
}

type localKey struct{}

type testEdge struct {
	t       *testing.T
	dir     string
	url     string
	control string
	cancel  context.CancelFunc
	done    chan error
	logs    *strings.Builder
	mu      sync.Mutex
}

// binary is the test binary under name (what the fake slot does).
func (te *testEdge) binary(name string) string {
	p := filepath.Join(te.dir, name)
	if _, err := os.Lstat(p); err != nil {
		self, err := os.Executable()
		if err != nil {
			te.t.Fatal(err)
		}
		if err := os.Symlink(self, p); err != nil {
			te.t.Fatal(err)
		}
	}
	return p
}

func startEdge(t *testing.T, first string, tweak func(*Options)) *testEdge {
	t.Helper()
	dir := testhome.ShortDir(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	t.Setenv(envTestPort, port)
	te := &testEdge{t: t, dir: dir, url: "http://" + ln.Addr().String(), control: filepath.Join(dir, "control.sock"),
		done: make(chan error, 1), logs: &strings.Builder{}}
	o := Options{Listeners: []net.Listener{ln}, Binary: te.binary(first), RunDir: filepath.Join(dir, "run"),
		Control: te.control, Version: "edge-test",
		Logf: func(f string, a ...any) {
			te.mu.Lock()
			fmt.Fprintf(te.logs, f+"\n", a...)
			te.mu.Unlock()
		},
		HoldMax: 10 * time.Second, StandbyWait: 10 * time.Second, ReleaseWait: 5 * time.Second, ActivateWait: 10 * time.Second}
	if tweak != nil {
		tweak(&o)
	}
	ctx, cancel := context.WithCancel(context.Background())
	te.cancel = cancel
	go func() { te.done <- Run(ctx, o) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-te.done:
		case <-time.After(15 * time.Second):
			t.Error("the edge did not stop")
		}
		if t.Failed() {
			te.mu.Lock()
			t.Logf("edge log:\n%s", te.logs.String())
			te.mu.Unlock()
		}
	})
	te.waitFor(first)
	te.waitControl(first)
	return te
}

var client = &http.Client{Timeout: 15 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}

func (te *testEdge) get(path string) (string, error) {
	resp, err := client.Get(te.url + path)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	return string(b), err
}

// waitFor waits until GET / is answered by the slot named name.
func (te *testEdge) waitFor(name string) string {
	te.t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	var last string
	for time.Now().Before(deadline) {
		body, err := te.get("/")
		if err == nil && strings.HasPrefix(body, name+" ") {
			return body
		}
		last = fmt.Sprint(body, err)
		time.Sleep(50 * time.Millisecond)
	}
	te.t.Fatalf("%s never answered; last: %s", name, last)
	return ""
}

// The edge relays to the slot and says whom: the slot sees the client's address and the one it connected to.
func TestRelaySaysWhom(t *testing.T) {
	te := startEdge(t, "v1", nil)
	body := te.waitFor("v1")
	f := strings.Fields(body)
	if len(f) != 4 || !strings.HasPrefix(f[2], "127.0.0.1:") || f[3] != strings.TrimPrefix(te.url, "http://") {
		t.Fatalf("GET / = %q, want v1 <slot> 127.0.0.1:<port> %s", body, strings.TrimPrefix(te.url, "http://"))
	}
}

// A binary that does not start never interrupts the one serving.
func TestSwitchToABinaryThatDoesNotStart(t *testing.T) {
	te := startEdge(t, "v1", nil)
	before := te.waitFor("v1")
	if _, err := Switch(te.control, te.binary("bad-standby"), "", time.Minute, nil); err == nil {
		t.Fatal("switching to a binary that exits: no error")
	}
	if after := te.waitFor("v1"); strings.Fields(after)[1] != strings.Fields(before)[1] {
		t.Fatalf("the slot serving changed: %q, then %q", before, after)
	}
}

// Failed switches in a row leave the serving slot reachable: a standby never takes its name, so it never takes (or
// deletes, as it exits) its sockets. A switch after them still hands over.
func TestFailedSwitchesInARowKeepTheServingSlot(t *testing.T) {
	te := startEdge(t, "v1", func(o *Options) { o.HoldMax = 3 * time.Second })
	slot := strings.Fields(te.waitFor("v1"))[1]
	for i := 1; i <= 3; i++ {
		if _, err := Switch(te.control, te.binary("bad-standby"), "", time.Minute, nil); err == nil {
			t.Fatalf("switch %d to a binary that exits: no error", i)
		}
		if body, err := te.get("/"); err != nil || !strings.HasPrefix(body, "v1 "+slot+" ") {
			t.Fatalf("after failed switch %d: GET / = %q %v, want slot %s's v1 to answer", i, body, err, slot)
		}
		if got := te.sockets(); len(got) != 1 || !strings.HasPrefix(got[0], "slot-"+slot+"-") {
			t.Fatalf("after failed switch %d the sockets are %v, want slot %s's only", i, got, slot)
		}
	}
	if _, err := Switch(te.control, te.binary("v2"), "", time.Minute, nil); err != nil {
		t.Fatalf("switch after the failed ones: %v", err)
	}
	next := strings.Fields(te.waitFor("v2"))[1]
	if next == slot {
		t.Fatalf("v2 serves as slot %s, the name v1 had", next)
	}
	if got := te.sockets(); len(got) != 1 || !strings.HasPrefix(got[0], "slot-"+next+"-") {
		t.Fatalf("after the switch the sockets are %v, want slot %s's only", got, next)
	}
}

// sockets are the slots' socket files in the edge's run directory.
func (te *testEdge) sockets() []string {
	te.t.Helper()
	paths, err := filepath.Glob(filepath.Join(te.dir, "run", "slot-*.sock"))
	if err != nil {
		te.t.Fatal(err)
	}
	for i := range paths {
		paths[i] = filepath.Base(paths[i])
	}
	return paths
}

// One that fails while taking over is replaced by the binary to go back to.
func TestSwitchFailingToTakeOverGoesBack(t *testing.T) {
	te := startEdge(t, "v1", nil)
	_, err := Switch(te.control, te.binary("bad-activate"), te.binary("v1"), time.Minute, nil)
	if err == nil || !strings.Contains(err.Error(), "cannot migrate") {
		t.Fatalf("switch: %v, want it to fail with the slot's reason", err)
	}
	te.waitFor("v1")
}

// The serving slot asks to be replaced (the hub's self-update): an unexpected build is refused, the right one serves.
func TestSlotAsksForTheSwitch(t *testing.T) {
	te := startEdge(t, "v1", nil)
	q := url.Values{"to": {te.binary("v2")}, "expect": {"9"}, "kind": {KindUpdate}}
	if body, err := te.get("/switch?" + q.Encode()); err != nil || !strings.Contains(body, "not 9") {
		t.Fatalf("switch to the wrong build: %q %v", body, err)
	}
	te.waitFor("v1")
	q.Set("expect", "2")
	go func() { _, _ = te.get("/switch?" + q.Encode()) }() // answered by v1 as it is released, or cut off
	te.waitFor("v2")
}

// Connections queued in a slot's socket when the edge releases it go to the next slot: a burst of new connections
// during many switches all get answers.
func TestSwitchesUnderLoad(t *testing.T) {
	te := startEdge(t, "v1", nil)
	var failed, served atomic.Int32
	stop := make(chan struct{})
	var wg sync.WaitGroup
	stopWorkers := sync.OnceFunc(func() { close(stop); wg.Wait() })
	t.Cleanup(stopWorkers)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				if body, err := te.get("/"); err != nil || !strings.HasPrefix(body, "v") {
					failed.Add(1)
					t.Logf("%q %v", body, err)
				} else {
					served.Add(1)
				}
			}
		}()
	}
	for i := 0; i < 6; i++ {
		to := "v2"
		if i%2 == 1 {
			to = "v1"
		}
		if _, err := Switch(te.control, te.binary(to), "", time.Minute, nil); err != nil {
			t.Fatalf("switch %d: %v", i, err)
		}
	}
	stopWorkers()
	if failed.Load() != 0 || served.Load() == 0 {
		t.Fatalf("%d failed, %d served across 6 switches", failed.Load(), served.Load())
	}
	t.Logf("%d requests across 6 switches, none failed", served.Load())
}

// Only what cannot have done anything on the released slot is replayed on the next one.
func TestReplayable(t *testing.T) {
	for sent, want := range map[string]bool{
		"":                               true,
		"\x16\x03\x01\x02\x00":           true, // TLS ClientHello: the slot never answered, so no request ran
		"GET /api/v1/ws HTTP/1.1\r\n":    true,
		"HEAD / HTTP/1.1\r\n":            true,
		"OPTIONS / HTTP/1.1\r\n":         true,
		"POST /api/v1/send HTTP/1.1\r\n": false,
		"DELETE /x HTTP/1.1\r\n":         false,
		"PUT /x HTTP/1.1\r\n":            false,
	} {
		if got := replayable([]byte(sent)); got != want {
			t.Errorf("replayable(%q) = %v, want %v", sent, got, want)
		}
	}
}

// A slot that answers early and half-closes (net/http after a 413, or a 401 on an upload whose body it did not read)
// still gets what the client sends after the answer: the edge passes the half-close on and keeps the other way open.
func TestRelayPassesTheSlotsHalfCloseOn(t *testing.T) {
	client, edgeClient := tcpPair(t)
	edgeUp, slot := tcpPair(t)
	r := &relay{client: edgeClient, up: edgeUp}
	go r.fromClient()
	go r.toClient(func() net.Conn { return nil })

	slotRead := make(chan string, 1)
	go func() {
		_, _ = slot.Write([]byte("answer"))
		_ = slot.CloseWrite()
		b, _ := io.ReadAll(slot)
		slotRead <- string(b)
	}()
	_ = client.SetDeadline(time.Now().Add(10 * time.Second))
	if b, err := io.ReadAll(client); err != nil || string(b) != "answer" {
		t.Fatalf("the client read %q, %v; want the answer, then the slot's half-close", b, err)
	}
	if _, err := client.Write([]byte("tail")); err != nil {
		t.Fatal(err)
	}
	_ = client.CloseWrite()
	select {
	case got := <-slotRead:
		if got != "tail" {
			t.Errorf("after its half-close the slot read %q, want %q", got, "tail")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the slot never saw the client's half-close")
	}
}

// A client that neither sends nor half-closes after the slot's half-close does not hold the relay open.
func TestRelayHalfCloseLingerIsBounded(t *testing.T) {
	_, edgeClient := tcpPair(t)
	edgeUp, slot := tcpPair(t)
	r := &relay{client: edgeClient, up: edgeUp, linger: 100 * time.Millisecond}
	go r.fromClient()
	go r.toClient(func() net.Conn { return nil })

	_, _ = slot.Write([]byte("answer"))
	_ = slot.CloseWrite()
	_ = slot.SetReadDeadline(time.Now().Add(10 * time.Second))
	if _, err := io.ReadAll(slot); err != nil {
		t.Fatalf("the slot's read ended with %v, want EOF once the linger is over", err)
	}
}

// tcpPair is both ends of a loopback TCP connection.
func tcpPair(t *testing.T) (*net.TCPConn, *net.TCPConn) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	accepted := make(chan net.Conn, 1)
	go func() {
		c, _ := ln.Accept()
		accepted <- c
	}()
	a, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	b := <-accepted
	if b == nil {
		t.Fatal("the loopback listener accepted nothing")
	}
	t.Cleanup(func() { _ = a.Close(); _ = b.Close() })
	return a.(*net.TCPConn), b.(*net.TCPConn)
}

// Nothing serves while a strict switch waits for the new slot's migration: a request that comes then is held, and the
// new slot alone gets it, once.
func TestARequestDuringAMigrationReachesOnlyTheMigratedSlot(t *testing.T) {
	migration := t.TempDir()
	t.Setenv(envTestMigration, migration)
	te := startEdge(t, "v1", nil)
	switchDone := make(chan error, 1)
	go func() {
		_, err := Switch(te.control, te.binary("m3"), te.binary("v1"), 10*time.Second, nil)
		switchDone <- err
	}()
	if !appears(filepath.Join(migration, "began")) {
		t.Fatal("the new slot never began its migration")
	}
	const operation = "fixture operation"
	gotConn := make(chan struct{}, 1)
	trace := &httptrace.ClientTrace{GotConn: func(httptrace.GotConnInfo) { gotConn <- struct{}{} }}
	ctx, cancel := context.WithTimeout(httptrace.WithClientTrace(t.Context(), trace), 8*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, te.url+"/op", strings.NewReader(operation))
	if err != nil {
		t.Fatal(err)
	}
	response := make(chan error, 1)
	go func() {
		resp, err := (&http.Client{}).Do(req)
		if err == nil {
			resp.Body.Close()
			if resp.StatusCode != http.StatusCreated {
				err = fmt.Errorf("operation status: %d", resp.StatusCode)
			}
		}
		response <- err
	}()
	select {
	case <-gotConn:
	case err := <-response:
		t.Fatalf("request failed during the migration: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if _, err := os.Stat(filepath.Join(migration, "op")); !os.IsNotExist(err) {
		t.Fatal("a slot processed the request before the migration ended")
	}
	if err := os.WriteFile(filepath.Join(migration, "end"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := <-switchDone; err != nil {
		t.Fatal(err)
	}
	if err := <-response; err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(filepath.Join(migration, "op")); err != nil || string(raw) != operation {
		t.Fatalf("the held request was not delivered exactly once: %q %v", raw, err)
	}
}

// A slot that crashes once it serves is started again on its own binary: the one before it may not know what this one
// already wrote.
func TestACrashedSlotStartsAgainOnItsOwnBinary(t *testing.T) {
	te := startEdge(t, "v1", nil)
	if _, err := Switch(te.control, te.binary("v2"), te.binary("v1"), 10*time.Second, nil); err != nil {
		t.Fatal(err)
	}
	crashed := strings.Fields(te.waitFor("v2"))[1]
	if body, err := te.get("/crash"); err == nil {
		t.Fatalf("the slot answered %q instead of crashing", body)
	}
	if next := strings.Fields(te.waitFor("v2"))[1]; next == crashed {
		t.Fatalf("slot %s still serves after its crash", next)
	}
}

func TestSourceSwitchRequiresCurrentPredecessor(t *testing.T) {
	e := &edge{}
	if err := e.switchTo(switchReq{m: Msg{PID: 123}}); err == nil || !strings.Contains(err.Error(), "serving slot changed") {
		t.Fatalf("lost predecessor: %v", err)
	}
}

func TestSourceRollbackCannotSkipQueuedCandidate(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "persona-hub")
	if err := os.WriteFile(path, []byte("A"), 0700); err != nil {
		t.Fatal(err)
	}
	image, err := readBinaryImage(path)
	if err != nil {
		t.Fatal(err)
	}
	e := &edge{active: &proc{hello: Msg{Version: "A"}, binary: path, image: image}}
	// Only the serialized edge can conclude that a refused switch left A in place.
	request := switchReq{m: Msg{SourceFrom: "B", Version: "A", Kind: KindRollback, Binary: path}}
	if err := e.switchTo(request); err != nil {
		t.Fatal(err)
	}
	e.active.hello.Version = "C"
	if err := e.switchTo(request); err == nil {
		t.Fatal("superseding generation displaced")
	}
	// Replacing path with a different same-size generation (even with matching
	// mtime and reused inode) must not match the previous image identity.
	replacement := filepath.Join(root, "replacement")
	if err := os.WriteFile(replacement, []byte("D"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(replacement, image.info.ModTime(), image.info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(replacement, path); err != nil {
		t.Fatal(err)
	}
	current, err := readBinaryImage(path)
	if err != nil {
		t.Fatal(err)
	}
	if image.same(current) {
		t.Fatal("different generation falsely matched previous binaryImage")
	}
}

func TestSourceFailureRestoresCanonicalImageOnly(t *testing.T) {
	root := t.TempDir()
	current, previous := filepath.Join(root, "persona-hub"), filepath.Join(root, "previous")
	for path, build := range map[string]string{current: "B", previous: "A"} {
		if err := os.WriteFile(path, []byte(build), 0700); err != nil {
			t.Fatal(err)
		}
	}
	selected, err := readBinaryImage(current)
	if err != nil {
		t.Fatal(err)
	}
	if err := restoreSourceBinary(current, previous, selected); err != nil {
		t.Fatal(err)
	}
	old, err := readBinaryImage(previous)
	if err != nil {
		t.Fatal(err)
	}
	live, err := readBinaryImage(current)
	if err != nil {
		t.Fatal(err)
	}
	if !old.same(live) {
		t.Fatal("predecessor not restored beside manager")
	}
	// A repeat restore after previous is already in place succeeds idempotently.
	if err := restoreSourceBinary(current, previous, selected); err != nil {
		t.Fatalf("idempotent restore failed: %v", err)
	}
	// Replace current with a new same-size generation ("C") carrying the exact
	// same mtime; even when the filesystem immediately reuses selected's freed
	// inode (common on ext4), restoreSourceBinary must refuse to overwrite it.
	other := filepath.Join(root, "other")
	if err := os.WriteFile(other, []byte("C"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(other, selected.info.ModTime(), selected.info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(other, current); err != nil {
		t.Fatal(err)
	}
	if err := restoreSourceBinary(current, previous, selected); err == nil {
		t.Fatal("overwrote a newer generation")
	}
	got, err := os.ReadFile(current)
	if err != nil || string(got) != "C" {
		t.Fatalf("newer generation content = %q, %v; want C", string(got), err)
	}
}
