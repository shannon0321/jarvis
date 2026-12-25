package node

import (
	"context"
	"encoding/json"
	"io"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func TestCompactRecoveryNativeHookSharesDeliveryCheckpoint(t *testing.T) {
	const sid = "11111111-2222-3333-4444-555555555555"
	for _, boundaryFirst := range []bool{false, true} {
		t.Run(map[bool]string{false: "hook first", true: "boundary first"}[boundaryFirst], func(t *testing.T) {
			n, _ := compactRecoveryTestNode(t, func(method string, raw json.RawMessage) (any, error) {
				var p struct {
					SessionID    string `json:"session_id"`
					RecoveryID   string `json:"recovery_id"`
					RecoveryOnly bool   `json:"recovery_only"`
				}
				if method != "assistant.context" || json.Unmarshal(raw, &p) != nil || p.SessionID != sid || p.RecoveryID == "" || !p.RecoveryOnly {
					t.Errorf("request: %s %s", method, raw)
				}
				return contextAnswer{RecoveryID: p.RecoveryID, Recovery: "native recovery block"}, nil
			})
			n.procs[sid] = &assistantProc{id: sid, agent: "claude"}
			n.state.Put(sid, sessions.Record{Launcher: "claude", Cwd: "/example"})
			if boundaryFirst {
				n.contextCompacted(sid)
			}
			in := compactStartHook(sid)
			out := n.compactRecoveryStart(t.Context(), sockRequest{Kind: "hook"}, in)
			if out == nil || out.HookSpecificOutput["additionalContext"] != "native recovery block" {
				t.Fatalf("hook output: %+v", out)
			}
			st, _ := n.state.Get(sid)
			if st.RecoveryPending == "" {
				t.Fatal("an unwritten hook reply consumed recovery")
			}
			n.compactRecoveryHookDelivered(out)
			if !boundaryFirst {
				n.contextCompacted(sid)
			}
			st, _ = n.state.Get(sid)
			if st.RecoveryPending != "" || st.RecoveryHookPending {
				t.Fatalf("native hook duplicated the boundary: %+v", st)
			}
			if block, _ := n.turnContext(sid, contextAnswer{RecoveryID: out.checkpoint, Recovery: "native recovery block"}); block != "" {
				t.Fatalf("platform input duplicated native recovery: %q", block)
			}
		})
	}
}

func TestCompactRecoveryNativeHookScopeAndTimeout(t *testing.T) {
	const sid = "11111111-2222-3333-4444-555555555555"
	release := make(chan struct{})
	n, asked := compactRecoveryTestNode(t, func(string, json.RawMessage) (any, error) { <-release; return contextAnswer{}, nil })
	n.procs[sid] = &assistantProc{id: sid, agent: "claude"}
	n.state.Put(sid, sessions.Record{Launcher: "claude", Cwd: "/example"})
	in := compactStartHook(sid)
	if out := n.compactRecoveryStart(t.Context(), sockRequest{ReportOnly: true}, in); out != nil {
		t.Fatal("report-only hook received owner context")
	}
	child := in
	child.AgentID = "child"
	if out := n.compactRecoveryStart(t.Context(), sockRequest{}, child); out != nil {
		t.Fatal("subagent received parent context")
	}
	startup := in
	startup.Source = "startup"
	if out := n.compactRecoveryStart(t.Context(), sockRequest{}, startup); out != nil {
		t.Fatal("ordinary startup received recovery")
	}
	if asked.Load() != 0 {
		t.Fatal("an excluded hook contacted the manager")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if out := n.compactRecoveryStart(ctx, sockRequest{}, in); out != nil {
		t.Fatal("timed out hook returned context")
	}
	close(release)
	st, _ := n.state.Get(sid)
	if st.RecoveryPending == "" {
		t.Fatal("timed out hook lost fallback recovery")
	}
	n.contextCompacted(sid)
	st, _ = n.state.Get(sid)
	if st.RecoveryPending == "" || st.RecoveryHookPending {
		t.Fatal("stream boundary lost the timed-out hook checkpoint")
	}
}

func compactRecoveryTestNode(t *testing.T, answer func(string, json.RawMessage) (any, error)) (n *Node, asked *atomic.Int64) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	n2hR, n2hW := io.Pipe()
	h2nR, h2nW := io.Pipe()
	t.Cleanup(func() { cancel(); n2hW.Close(); h2nW.Close(); n2hR.Close(); h2nR.Close() })
	n, _ = testNode(t)
	n.peer = rpc.New("n", n2hW)
	hub := rpc.New("h", h2nW)
	asked = &atomic.Int64{}
	hub.OnRequest = func(_ context.Context, method string, raw json.RawMessage) (any, error) {
		asked.Add(1)
		return answer(method, raw)
	}
	go hub.Serve(ctx, n2hR)
	go n.peer.Serve(ctx, h2nR)
	return n, asked
}

func compactStartHook(sid string) hookInput {
	return hookInput{HookEventName: "SessionStart", SessionID: sid, Cwd: "/example", Source: "compact"}
}
