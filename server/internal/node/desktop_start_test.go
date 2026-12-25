package node

import (
	"context"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func TestDesktopStartsRefuseScopedNode(t *testing.T) {
	n := &Node{sessionScope: &nodeSessionScope{codex: t.TempDir()}}
	oldCLI := codexAppCLI
	codexAppCLI = func() (string, error) { t.Fatal("scoped node discovered a global CLI"); return "", nil }
	t.Cleanup(func() { codexAppCLI = oldCLI })
	list := []proto.Launcher{{Name: "claude"}}
	if got, added := n.withCodexAppLauncher(list); added || len(got) != 1 {
		t.Fatal("scoped node offered Codex App")
	}
	params := runtimeStartParams{Cwd: filepath.Join(t.TempDir(), "must-not-exist"), Prompt: "hello"}
	for _, start := range []func(context.Context, runtimeStartParams, string) (*proto.Session, error){n.newCodexAppChat} {
		_, err := start(context.Background(), params, "")
		var re *rpc.Error
		if !errors.As(err, &re) || re.Code != "desktop_scope_unavailable" || deliveredOf(re) != deliveredNone {
			t.Fatalf("scoped creation = %v", err)
		}
	}
}

func checkDesktopCreationError(t *testing.T, err error, id string) {
	t.Helper()
	var re *rpc.Error
	if !errors.As(err, &re) || re.Code != "desktop_start_incomplete" || deliveredOf(re) != deliveredUnknown {
		t.Fatalf("created session failure must prevent creation retry: %v", err)
	}
	var data struct {
		Created   bool          `json:"created"`
		SessionID string        `json:"session_id"`
		Session   proto.Session `json:"session"`
	}
	if json.Unmarshal(re.Data, &data) != nil || !data.Created || data.SessionID != id || data.Session.SessionID != id {
		t.Fatalf("partial session was lost: %s", re.Data)
	}
}

func TestCodexAppFirstMessageFailurePreservesCreatedSession(t *testing.T) {
	n, _, seed, _ := codexAppNode(t)
	openCodexThread = func(string) error { return errors.New("desktop window unavailable") }
	_, err := startCodexApp(t, n, map[string]any{"cwd": t.TempDir(), "launcher": codexAppLauncher, "prompt": "hello"})
	seeds := seed.seeded()
	if len(seeds) != 1 {
		t.Fatalf("created %d sessions", len(seeds))
	}
	checkDesktopCreationError(t, err, n.codexPublicID(n.codexHome(), seeds[0].thread))
}
