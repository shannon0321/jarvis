package node

import (
	"context"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/node/harness/codex"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex/appserver/external"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/testhome"
)

// A Unix endpoint whose socket is missing is not dialled again on the next call; once its app-server listens there,
// the next call joins it.
func TestCodexRemoteBackoffJoinsANewSocketAtOnce(t *testing.T) {
	n := remoteTestNode(t)
	home := t.TempDir()
	dir := testhome.ShortDir(t)
	socket := filepath.Join(dir, "app-server-control.sock")
	spec := proto.CodexServer{ID: "unix", Home: codex.CanonicalHome(home, n.home), Endpoint: "unix://" + socket}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	retry := func() (external.RetryAttempt, bool) {
		n.codices.mu.Lock()
		defer n.codices.mu.Unlock()
		_, live := n.codices.remotes[spec.ID]
		return n.codices.retries[spec.ID], live
	}

	n.ensureCodexRemote(ctx, spec)
	waitFor(t, "the failed attempt", func() bool { b, live := retry(); return !live && b.Failures == 1 })
	first, _ := retry()
	n.ensureCodexRemote(ctx, spec)
	if b, live := retry(); live || !b.At.Equal(first.At) {
		t.Fatal("dialled again at once, the socket still missing")
	}

	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	_ = os.Chmod(socket, 0o600)
	f := &remoteFixture{home: home, threads: []string{remoteRaw}}
	server := &http.Server{Handler: http.HandlerFunc(f.serve)}
	go server.Serve(ln)
	defer server.Close()
	n.ensureCodexRemote(ctx, spec)
	waitFor(t, "joined the new socket", func() bool {
		_, _, err := n.codexOwner(n.registerCodex(home, remoteRaw, ""))
		return err == nil
	})
	n.codices.mu.Lock()
	c := n.codices.remotes[spec.ID]
	n.codices.mu.Unlock()
	c.close()
	waitFor(t, "the backoff cleared", func() bool { b, live := retry(); return !live && b.Failures == 0 })
}
