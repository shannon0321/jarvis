package node

import (
	"context"
	"io"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/node/harness/agy/agyruntime"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestBuiltInCompanionsProtectActiveSessionsDuringReload(t *testing.T) {
	for _, kind := range []string{agyRuntimeID, "claude", "codex"} {
		t.Run(kind, func(t *testing.T) {
			runtime := NewRuntimeHost("fixture", "")
			host := &runtimeConn{ready: true, builtin: kind, hello: runtimeHello{Runtime: kind}}
			runtime.reg.conns[1] = host
			for _, session := range []proto.Session{
				{Starting: true}, {Status: proto.StatusWorking}, {Status: proto.StatusBlocked},
				{Status: proto.StatusIdle, Compaction: &proto.Compaction{State: proto.CompactionRunning}},
			} {
				host.sessions = []proto.Session{session}
				if !runtime.CompanionsBusy() {
					t.Fatalf("reload admitted while a companion was active: %+v", session)
				}
			}
			for _, session := range []proto.Session{
				{Status: proto.StatusIdle, Background: []proto.BackgroundTask{{ID: "command"}}},
				{Status: proto.StatusIdle, Subagents: []proto.Subagent{{ID: "child", Running: true}}},
			} {
				host.sessions = []proto.Session{session}
				// Antigravity's servers end with the runtime host too, so their background work holds a reload.
				if !runtime.CompanionsBusy() {
					t.Fatalf("reload admitted with background-only work in %s", kind)
				}
			}
			host.sessions = []proto.Session{{Status: proto.StatusIdle}}
			if runtime.CompanionsBusy() {
				t.Fatal("idle companion incorrectly prevents reload")
			}
		})
	}
}

type testAgyCompanionLink struct{ serving chan struct{} }

func (link testAgyCompanionLink) OpenAgyDriver(context.Context, string) (agyruntime.CompanionDriver, func(), error) {
	return link, func() {}, nil
}

func (link testAgyCompanionLink) ConnectAgyDriver(_ context.Context, conn io.ReadWriteCloser) {
	_ = conn.Close()
}

func (link testAgyCompanionLink) Serve(ctx context.Context, conn io.ReadWriteCloser) error {
	defer conn.Close()
	close(link.serving)
	<-ctx.Done()
	return ctx.Err()
}

func (link testAgyCompanionLink) OverlayNotices(string) []proto.Item { return nil }

func runTestAgyCompanion(t *testing.T, host *RuntimeHost, instance string) {
	t.Helper()
	link := testAgyCompanionLink{serving: make(chan struct{})}
	host.agy.Start(t.Context(), link, func() string { return instance }, t.Logf)
	t.Cleanup(host.agy.Stop)
	<-link.serving
}
