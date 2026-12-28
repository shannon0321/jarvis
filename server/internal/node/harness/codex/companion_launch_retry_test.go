package codex

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// failingLauncher ends each process it starts before its app-server's first frame, until ends of them did. It keeps what
// every process was given.
type failingLauncher struct {
	t        *testing.T
	mu       sync.Mutex
	ends     int
	launches int
	given    []string
	apps     chan *appFixture
}

func (l *failingLauncher) Spawn(context.Context, Launch) (io.ReadWriteCloser, error) {
	native, app := newAppFixture(l.t)
	l.mu.Lock()
	l.launches++
	fails := l.launches <= l.ends
	l.mu.Unlock()
	if !fails {
		l.apps <- app
		return native, nil
	}
	go func() {
		if app.read.Scan() {
			l.keep(app.read.Text())
		}
		_ = app.stream.Close()
	}()
	return native, nil
}

func (l *failingLauncher) keep(line string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.given = append(l.given, line)
}

// failing makes the next n launches fail, and says how many there were before.
func (l *failingLauncher) failing(n int) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.ends = l.launches + n
	return l.launches
}

// told is how many of the frames given to any process hold text, and how many processes there were.
func (l *failingLauncher) told(text string) (frames, launches int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, line := range l.given {
		if strings.Contains(line, text) {
			frames++
		}
	}
	return frames, l.launches
}

// serve plays the app-server that came up: it answers the handshake, the thread and every turn.
func (l *failingLauncher) serve(ctx context.Context) {
	var app *appFixture
	select {
	case app = <-l.apps:
	case <-ctx.Done():
		return
	}
	for app.read.Scan() {
		l.keep(app.read.Text())
		var request Message
		if err := json.Unmarshal(app.read.Bytes(), &request); err != nil || len(request.ID) == 0 {
			continue
		}
		switch request.Method {
		case "thread/start", "thread/resume":
			app.answer(request, map[string]any{"thread": map[string]string{"id": "thread-main"}, "model": "fixture"})
		case "turn/start":
			app.answer(request, map[string]any{"turn": map[string]string{"id": "turn-1"}})
			app.onThread("turn/completed", map[string]any{"turn": map[string]string{"id": "turn-1", "status": "completed"}})
		default:
			app.answer(request, map[string]any{})
		}
	}
}

func companionFrom(t *testing.T, launcher *failingLauncher) *rpc.Peer {
	t.Helper()
	r := NewRuntime(Config{Dialect: "codex", Clock: clockFixture{}, TicketIssuer: ticketFixture{}, Spawner: launcher,
		PersonaExecutable: filepath.Join(string(filepath.Separator), "fixture", "personad"),
		Profiles:          []Profile{{Name: "codex", Command: "codex"}}})
	runtimeSide, nodeSide := net.Pipe()
	t.Cleanup(func() { _ = runtimeSide.Close(); _ = nodeSide.Close() })
	node := rpc.New("node", nodeSide)
	node.OnRequest = func(context.Context, string, json.RawMessage) (any, error) { return map[string]bool{"ok": true}, nil }
	go func() { _ = node.Serve(t.Context(), nodeSide) }()
	go func() { _ = r.Serve(t.Context(), runtimeSide) }()
	return node
}

// wantLaunchFailed fails the test unless err is a launch that failed, saying that its message went nowhere.
func wantLaunchFailed(t *testing.T, err error) {
	t.Helper()
	var refused *rpc.Error
	var data struct{ Delivered string }
	if !errors.As(err, &refused) || refused.Code != "launch_failed" || json.Unmarshal(refused.Data, &data) != nil || data.Delivered != "none" {
		t.Fatalf("the start ended with %#v, want launch_failed with nothing delivered", err)
	}
}

const codexLaunchPrompt = "Check the example build"

// The app-server answers the handshake before it is given a message, so a launcher that ended first has taken none. The
// launch is made again, and the message goes to the one process that came up.
func TestAFailedCodexLaunchIsMadeAgainAndTheMessageGoesInOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		launcher := &failingLauncher{t: t, ends: 2, apps: make(chan *appFixture, 1)}
		node := companionFrom(t, launcher)
		go launcher.serve(t.Context())
		if err := node.Call(t.Context(), "session.start", map[string]string{"launcher": "codex", "prompt": codexLaunchPrompt}, nil); err != nil {
			t.Fatalf("session.start: %v", err)
		}
		if frames, launches := launcher.told(codexLaunchPrompt); frames != 1 || launches != 3 {
			t.Fatalf("the message went in %d times over %d launches, want once over 3", frames, launches)
		}
	})
}

// A launcher that never comes up fails the start, and the message of a send that wakes a session, as not delivered.
func TestACodexLauncherThatNeverComesUpDeliversNothing(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		launcher := &failingLauncher{t: t, apps: make(chan *appFixture, 1)}
		node := companionFrom(t, launcher)
		go launcher.serve(t.Context())
		var started struct{ Session proto.Session }
		if err := node.Call(t.Context(), "session.start", map[string]string{"launcher": "codex", "prompt": "Begin"}, &started); err != nil {
			t.Fatalf("session.start: %v", err)
		}
		id := started.Session.SessionID
		if err := node.Call(t.Context(), "session.close", map[string]string{"session_id": id}, nil); err != nil {
			t.Fatalf("session.close: %v", err)
		}
		for method, params := range map[string]map[string]string{
			"session.send":  {"session_id": id, "text": codexLaunchPrompt},
			"session.start": {"launcher": "codex", "prompt": codexLaunchPrompt},
		} {
			before, begun := launcher.failing(100), time.Now()
			err := node.Call(t.Context(), method, params, nil)
			frames, launches := launcher.told(codexLaunchPrompt)
			t.Logf("%s: %v; %d launches in %s, message written %d times", method, err, launches-before, time.Since(begun), frames)
			wantLaunchFailed(t, err)
			if frames != 0 || launches-before != 4 || time.Since(begun) > 10*time.Second {
				t.Fatalf("%s: the message went in %d times over %d launches in %s", method, frames, launches-before, time.Since(begun))
			}
		}
	})
}

// Stopping a Codex session while a cold send is waiting to retry a failed launch ends the retry without sending the message.
func TestCodexStopDuringFailedLaunchRetryDoesNotSendMessage(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		launcher := &failingLauncher{t: t, apps: make(chan *appFixture, 2)}
		node := companionFrom(t, launcher)
		go launcher.serve(t.Context())
		var started struct{ Session proto.Session }
		if err := node.Call(t.Context(), "session.start", map[string]string{"launcher": "codex", "prompt": "Begin"}, &started); err != nil {
			t.Fatalf("session.start: %v", err)
		}
		id := started.Session.SessionID
		if err := node.Call(t.Context(), "session.close", map[string]string{"session_id": id}, nil); err != nil {
			t.Fatalf("session.close: %v", err)
		}
		launcher.failing(1)
		go launcher.serve(t.Context())
		sendErr := make(chan error, 1)
		go func() {
			sendErr <- node.Call(t.Context(), "session.send", map[string]string{"session_id": id, "text": codexLaunchPrompt}, nil)
		}()
		synctest.Wait()
		if err := node.Call(t.Context(), "session.stop", map[string]string{"session_id": id}, nil); err != nil {
			t.Fatalf("session.stop: %v", err)
		}
		if err := <-sendErr; err == nil {
			t.Fatal("stopped cold send succeeded instead of aborting")
		}
		if frames, _ := launcher.told(codexLaunchPrompt); frames != 0 {
			t.Fatalf("stopped message was written %d times, want 0", frames)
		}
	})
}

// Archiving a Codex session while a cold send is retrying a failed launch cancels the send and keeps the session archived.
func TestCodexArchiveDuringFailedLaunchRetryStaysArchived(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		launcher := &failingLauncher{t: t, apps: make(chan *appFixture, 2)}
		node := companionFrom(t, launcher)
		go launcher.serve(t.Context())
		var started struct{ Session proto.Session }
		if err := node.Call(t.Context(), "session.start", map[string]string{"launcher": "codex", "prompt": "Begin"}, &started); err != nil {
			t.Fatalf("session.start: %v", err)
		}
		id := started.Session.SessionID
		if err := node.Call(t.Context(), "session.close", map[string]string{"session_id": id}, nil); err != nil {
			t.Fatalf("session.close: %v", err)
		}
		launcher.failing(1)
		go launcher.serve(t.Context())
		sendErr := make(chan error, 1)
		go func() {
			sendErr <- node.Call(t.Context(), "session.send", map[string]string{"session_id": id, "text": codexLaunchPrompt}, nil)
		}()
		synctest.Wait()
		if err := node.Call(t.Context(), "session.archive", map[string]string{"session_id": id}, nil); err != nil {
			t.Fatalf("session.archive: %v", err)
		}
		if err := <-sendErr; err == nil {
			t.Fatal("cold send succeeded after session was archived")
		}
		if frames, _ := launcher.told(codexLaunchPrompt); frames != 0 {
			t.Fatalf("archived session's message was written %d times, want 0", frames)
		}
		var refused *rpc.Error
		if err := node.Call(t.Context(), "session.send", map[string]string{"session_id": id, "text": "after archive"}, nil); !errors.As(err, &refused) || refused.Code != "unsupported" {
			t.Fatalf("send after archive got %v, want unsupported (archived)", err)
		}
	})
}
