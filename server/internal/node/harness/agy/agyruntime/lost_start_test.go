package agyruntime

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/node/harness/agy/agyruntime/acp"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// launchRecords plays the records that server starts leave on the disk of a computer, which its runners share.
type launchRecords struct {
	mu         sync.Mutex
	launched   map[string]bool
	unreadable error
	killed     bool // the runner at a start was: nothing takes the start's record back
}

func (l *launchRecords) kill() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.killed = true
}

func (l *launchRecords) set(id string, launched bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.launched == nil {
		l.launched = map[string]bool{}
	}
	l.launched[id] = launched || l.killed && l.launched[id]
}

func (l *launchRecords) keep(cfg *RuntimeConfig) {
	start := cfg.Start
	cfg.Start = func(ctx context.Context, id, cwd, launcher, ticket string, profile ServerProfile) (Server, error) {
		l.set(id, true)
		return start(ctx, id, cwd, launcher, ticket, profile)
	}
	cfg.OwnsSession = func(id string) (bool, error) {
		l.mu.Lock()
		defer l.mu.Unlock()
		return l.launched[id], l.unreadable
	}
	cfg.DisownSession = func(id string) error { l.set(id, false); return nil }
}

func (f *fixture) catalog(t *testing.T, body string) {
	t.Helper()
	path := filepath.Join(f.data, "cache", "conversation_metadata.json")
	if err := errors.Join(os.MkdirAll(filepath.Dir(path), 0o700), os.WriteFile(path, []byte(body), 0o600)); err != nil {
		t.Fatal(err)
	}
}

const readCatalog = `{"conversations":{}}`

// answer is what the runtime says of session id to a read: "listed", "unknown_session", or "" for a not_found that
// proves nothing.
func (f *fixture) answer(t *testing.T, id string) string {
	t.Helper()
	_, err := runtimeCall(t, f.r, "session.items", id, nil)
	if err == nil {
		return "listed"
	}
	var refusal *rpc.Error
	if !errors.As(err, &refusal) || refusal.Code != proto.CodeNotFound {
		t.Fatalf("read of %s: %v, want a page or not_found", id, err)
	}
	var data struct {
		Reason string `json:"reason"`
	}
	if len(refusal.Data) != 0 && json.Unmarshal(refusal.Data, &data) != nil {
		t.Fatalf("read of %s: data %s", id, refusal.Data)
	}
	return data.Reason
}

func (f *fixture) wantAnswer(t *testing.T, id, want, when string) {
	t.Helper()
	if got := f.answer(t, id); got != want {
		t.Fatalf("%s: %q, want %q", when, got, want)
	}
}

// A start whose answer was lost has a task waiting for its Agent. The runtime says that there will be none only when it
// has seen all there is to see: never from a catalog it could not read, a launch record it could not read, or a start
// that still runs. A start that failed takes back what it left, so the runtime can say so of it too.
func TestTheRuntimeRulesOutOnlyAStartThatIsOver(t *testing.T) {
	const id = "agy-" + fixtureCascade
	synctest.Test(t, func(t *testing.T) {
		var disk launchRecords
		f := newFixture(t, disk.keep)
		defer f.close()
		f.wantAnswer(t, id, "", "the catalog is missing")
		f.catalog(t, `{"conversations":`)
		f.wantAnswer(t, id, "", "the catalog is cut off")
		f.catalog(t, readCatalog)
		f.wantAnswer(t, id, proto.NotFoundUnknownSession, "everything was read and nothing was started")
		disk.unreadable = os.ErrPermission
		f.wantAnswer(t, id, "", "the launch records cannot be read")
		disk.unreadable = nil

		// The server does not answer: the start waits out its limit and then stops it.
		hung := f.call(t, "session.start", id, map[string]any{"cwd": f.cwd})
		server := f.agent(t)
		server.expect(t, acp.MethodInitialize)
		disk.set(id, false) // the start alone is enough
		f.wantAnswer(t, id, "", "the start waits for its server")
		if !f.r.Busy() {
			t.Fatal("a runner told to drain would end during the start")
		}
		disk.set(id, true)
		time.Sleep(harness.SessionOpenTimeout - time.Second)
		f.wantAnswer(t, id, "", "a second before the start gives up")
		if err := hung.wait(t); err == nil || !stopped(server) {
			t.Fatalf("the start ended with %v, its server stopped: %t", err, stopped(server))
		}
		f.wantAnswer(t, id, proto.NotFoundUnknownSession, "the start failed")
		if f.r.Busy() {
			t.Fatal("the failed start holds its runner")
		}

		// The server opens its conversation, and then the start fails: it asked for a model that is not offered.
		refused := f.call(t, "session.start", id, map[string]any{"cwd": f.cwd, "model": "not-offered"})
		server = f.agent(t)
		server.open(t, acp.MethodSessionNew)
		if err := refused.wait(t); err == nil || !stopped(server) {
			t.Fatalf("the refused start ended with %v, its server stopped: %t", err, stopped(server))
		}
		f.wantAnswer(t, id, proto.NotFoundUnknownSession, "the start was refused after its server opened")

		if _, server = f.started(t, nil); stopped(server) {
			t.Fatal("the session has no server")
		}
		f.wantAnswer(t, id, "listed", "the session is up")
		f.wantAnswer(t, "agy-"+fixtureConversation, "listed", "the session under its conversation's name")
	})
}

// What one runner does not know another may: one of another build that still runs can be at the start, and so can one
// that was told to drain. A runner that ended in the middle of a start tells nobody how far it came. Only its launch
// record says that there was one, so no runner after it takes its own empty memory for proof.
func TestNoRunnerRulesOutAnothersStart(t *testing.T) {
	const id, other = "agy-" + fixtureCascade, "agy-" + fixtureChild
	synctest.Test(t, func(t *testing.T) {
		var disk launchRecords
		first := newFixture(t, disk.keep)
		first.catalog(t, readCatalog)
		first.wantAnswer(t, id, proto.NotFoundUnknownSession, "the only runner")

		beside := true
		next := newFixture(t, func(cfg *RuntimeConfig) {
			disk.keep(cfg)
			cfg.State, cfg.Data, cfg.Home, cfg.Generation = first.r.cfg.State, first.r.cfg.Data, first.r.cfg.Home, "new-build"
			cfg.Elder = func() bool { return beside }
		})
		defer next.close()
		start := first.call(t, "session.start", id, map[string]any{"cwd": first.cwd})
		first.agent(t).expect(t, acp.MethodInitialize)
		first.r.Drain(true)
		first.wantAnswer(t, other, "", "the runner told to drain")
		next.wantAnswer(t, other, "", "the runner beside another one")
		first.r.Drain(false)
		first.wantAnswer(t, other, proto.NotFoundUnknownSession, "the runner that is current again")

		disk.kill()
		first.close()
		time.Sleep(harness.SessionOpenTimeout)
		if err := start.wait(t); err == nil {
			t.Fatal("the start outlived its runner")
		}
		beside = false
		next.wantAnswer(t, other, proto.NotFoundUnknownSession, "the runner left alone, of an id nobody started")
		next.wantAnswer(t, id, "", "the runner left alone, of the start the other one ended in")
	})
}
