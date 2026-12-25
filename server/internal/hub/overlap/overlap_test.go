package overlap

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/db"
)

// A database the build itself migrated is unchanged by it; one recorded by a newer build, one recorded with another
// migration than this build carries, and one that is not there are not (the edge then switches strictly).
func TestCheckTellsWhetherTheBuildChangesTheSchema(t *testing.T) {
	ctx := context.Background()
	fresh := func(t *testing.T) string {
		t.Helper()
		path := filepath.Join(t.TempDir(), "hub.sqlite")
		d, err := db.Open(ctx, path, db.HubSet)
		if err != nil {
			t.Fatal(err)
		}
		d.Close()
		return path
	}
	edit := func(t *testing.T, path, statement string) {
		t.Helper()
		d, err := db.Attach(ctx, path, db.HubSet)
		if err != nil {
			t.Fatal(err)
		}
		defer d.Close()
		if _, err := d.Exec(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	t.Run("same migrations", func(t *testing.T) {
		if unchanged, err := Check(ctx, fresh(t)); err != nil || !unchanged {
			t.Fatalf("Check = %v, %v; want unchanged", unchanged, err)
		}
	})
	t.Run("recorded by a newer build", func(t *testing.T) {
		path := fresh(t)
		edit(t, path, `INSERT INTO schema_migrations (part, version, name, applied_at) VALUES ('hub', 99991231235959, '99991231235959_later.sql', persona_now())`)
		if unchanged, err := Check(ctx, path); err != nil || unchanged {
			t.Fatalf("Check = %v, %v; want changed", unchanged, err)
		}
	})
	t.Run("recorded otherwise", func(t *testing.T) {
		// Another migration under a version this build carries: what it would apply is not what the database has.
		path := fresh(t)
		edit(t, path, `UPDATE schema_migrations SET name = name || '.older' WHERE part = 'hub' AND version = (SELECT MAX(version) FROM schema_migrations WHERE part = 'hub')`)
		if unchanged, err := Check(ctx, path); err != nil || unchanged {
			t.Fatalf("Check = %v, %v; want changed", unchanged, err)
		}
	})
	t.Run("no database", func(t *testing.T) {
		if unchanged, err := Check(ctx, filepath.Join(t.TempDir(), "missing.sqlite")); err == nil || unchanged {
			t.Fatalf("Check = %v, %v; want an error", unchanged, err)
		}
	})
}

// serve runs handler on a loopback server and returns it with its URL; the listener is closed the way serveHTTP's
// stop closes it, before StopHTTP.
func serve(t *testing.T, handler http.HandlerFunc) (*http.Server, net.Listener, string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: handler}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return srv, ln, "http://" + ln.Addr().String()
}

// get starts a request and returns its whole body or error once it ends; started closes when the handler runs.
func get(url string) <-chan string {
	out := make(chan string, 1)
	go func() {
		resp, err := http.Get(url)
		if err != nil {
			out <- "error: " + err.Error()
			return
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		if err != nil {
			out <- string(b) + " error: " + err.Error()
			return
		}
		out <- string(b)
	}()
	return out
}

// Released (and serving alone), the requests' context ends at once and they get the step's budget.
func TestStopHTTPReleasedCancelsTheRequests(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan struct{})
	srv, ln, url := serve(t, func(w http.ResponseWriter, r *http.Request) {
		close(started)
		select {
		case <-ctx.Done():
			fmt.Fprint(w, "cancelled")
		case <-time.After(10 * time.Second):
			fmt.Fprint(w, "ran on")
		}
	})
	body := get(url)
	<-started
	_ = ln.Close()
	stepped := false
	ended := StopHTTP([]*http.Server{srv}, false, cancel, func(stop func(context.Context) error) {
		stepped = true
		sctx, done := context.WithTimeout(context.Background(), 5*time.Second)
		defer done()
		_ = stop(sctx)
	}, t.Logf)
	select {
	case <-ended:
	default:
		t.Fatal("StopHTTP returned before the requests ended")
	}
	if !stepped {
		t.Fatal("the shutdown did not run as a step of the stop")
	}
	if got := <-body; got != "cancelled" {
		t.Fatalf("the request answered %q; want its context cancelled", got)
	}
}

// Drained, StopHTTP returns at once; the request in flight keeps its context and finishes whole; the channel closes,
// and the context ends, only after it.
func TestStopHTTPDrainedLetsTheRequestsFinish(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	started := make(chan struct{})
	var cancelledEarly atomic.Bool
	srv, ln, url := serve(t, func(w http.ResponseWriter, r *http.Request) {
		close(started)
		for i := range 5 {
			if ctx.Err() != nil {
				cancelledEarly.Store(true)
			}
			fmt.Fprintf(w, "part %d;", i)
			http.NewResponseController(w).Flush()
			time.Sleep(100 * time.Millisecond)
		}
	})
	body := get(url)
	<-started
	_ = ln.Close()
	ended := StopHTTP([]*http.Server{srv}, true, cancel, func(func(context.Context) error) {
		t.Error("a drained stop ran the shutdown as a step: it would cut the requests at the step's budget")
	}, t.Logf)
	select {
	case <-ended:
		t.Fatal("StopHTTP waited for the requests in flight")
	default:
	}
	if got, want := <-body, "part 0;part 1;part 2;part 3;part 4;"; got != want {
		t.Fatalf("the drained request answered %q; want %q", got, want)
	}
	select {
	case <-ended:
	case <-time.After(10 * time.Second):
		t.Fatal("the channel never closed after the request ended")
	}
	if cancelledEarly.Load() {
		t.Fatal("the requests' context ended while one was still in flight")
	}
	if ctx.Err() == nil {
		t.Fatal("the requests' context was never cancelled")
	}
}

// A drained slot gives up the writer's lock before it says drained, and returns only once its requests ended; a slot
// that is not draining does none of it.
func TestHandoverOrder(t *testing.T) {
	var mu sync.Mutex
	var steps []string
	step := func(s string) {
		mu.Lock()
		steps = append(steps, s)
		mu.Unlock()
	}
	requests := make(chan struct{})
	go func() {
		time.Sleep(50 * time.Millisecond)
		step("requests ended")
		close(requests)
	}()
	Handover(true, func() { step("release") }, func() { step("drained") }, requests, t.Logf)
	mu.Lock()
	defer mu.Unlock()
	if got := strings.Join(steps, ", "); got != "release, drained, requests ended" {
		t.Fatalf("handover ran %s", got)
	}
	Handover(false, func() { t.Error("released without a drain") }, func() { t.Error("drained without a drain") }, nil, t.Logf)
}
