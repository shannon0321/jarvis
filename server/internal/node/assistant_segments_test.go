package node

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func TestRetiredAgySegmentCloseReachesItsRuntimeOnlyWhenRetired(t *testing.T) {
	n, home := testNode(t)
	const id = "agy-12345678-1234-4321-9876-123456789012"
	n.state.Put(id, sessions.Record{Cwd: identity.AssistantDir(home), Launcher: "agy", IsMain: true})
	n.runtimes = newRuntimeRegistry()
	params := map[string]any{"session_id": id}
	if _, err := nodeCall(t, n, "assistant.segment.retire", params); err != nil {
		t.Fatal(err)
	}
	if _, err := nodeCall(t, n, "session.close", params); rpcCode(err) != "runtime_away" {
		t.Fatalf("close falsely acknowledged by an absent runner: %v", err)
	}
	node, driver := net.Pipe()
	t.Cleanup(func() { node.Close(); driver.Close() })
	client, server := rpc.New("node", node), rpc.New("driver", driver)
	h := n.runtimes.add(nil)
	h.peer, h.ready, h.builtinAgy = client, true, true
	h.hello.Runtime, h.hello.Agent = "agy", "agy"
	h.sessions = []proto.Session{{SessionID: id, Status: proto.StatusIdle}}
	n.runtimes.owner[id] = h
	var calls atomic.Int32
	server.OnRequest = func(_ context.Context, method string, raw json.RawMessage) (any, error) {
		var p runtimeCallParams
		if err := json.Unmarshal(raw, &p); err != nil || method != "session.close" || p.SessionID != id || !p.OnlyIdle {
			return nil, fmt.Errorf("unexpected request %s %s", method, raw)
		}
		calls.Add(1)
		return nil, nil
	}
	go func() { _ = client.Serve(t.Context(), node) }()
	go func() { _ = server.Serve(t.Context(), driver) }()
	if _, err := nodeCall(t, n, "session.close", params); err != nil || calls.Load() != 1 {
		t.Fatalf("retired close did not reach its runner: calls=%d, err=%v", calls.Load(), err)
	}
	if _, err := nodeCall(t, n, "assistant.segment.restore", params); err != nil {
		t.Fatal(err)
	}
	if _, err := nodeCall(t, n, "session.close", params); err != nil || calls.Load() != 1 {
		t.Fatalf("resident Main was sent a process close: calls=%d, err=%v", calls.Load(), err)
	}
}

func TestSegmentPreparationIsEmptyAndReceiptedAndRetirementIsReversible(t *testing.T) {
	f := cliTest(t)
	ctx := t.Context()
	request := map[string]any{"operation_id": "scoped-operation", "launcher": "claude", "cwd": t.TempDir(), "text": "must not become a turn"}
	raw, err := nodeCall(t, f.n, "assistant.segment.prepare", request)
	if err != nil {
		t.Fatal(err)
	}
	var receipt struct {
		SessionID string `json:"session_id"`
		Prepared  bool   `json:"prepared"`
	}
	if err = json.Unmarshal(raw, &receipt); err != nil || !receipt.Prepared || receipt.SessionID == "" {
		t.Fatalf("preparation: %s %v", raw, err)
	}
	again, err := nodeCall(t, f.n, "assistant.segment.prepare", request)
	if err != nil || string(again) != string(raw) {
		t.Fatalf("replay created another session: %s %v", again, err)
	}
	saved, _ := f.n.state.Get(receipt.SessionID)
	if saved.SegmentOperation != "scoped-operation" {
		t.Fatalf("preparation lost the receipt: %+v", saved)
	}
	input, _ := os.ReadFile(filepath.Join(f.dir, "stdin.jsonl"))
	if strings.Contains(string(input), `"type":"user"`) || strings.Contains(string(input), "must not become a turn") {
		t.Fatalf("preparation ran a prompt: %s", input)
	}
	if _, err = nodeCall(t, f.n, "assistant.segment.retire", map[string]any{"session_id": receipt.SessionID}); err != nil {
		t.Fatal(err)
	}
	_, err = nodeCall(t, f.n, "assistant.send", map[string]any{"session_id": receipt.SessionID, "text": "blocked"})
	var refused *rpc.Error
	if !errors.As(err, &refused) || refused.Code != "conversation_retired" {
		t.Fatalf("retired session resumed: %v", err)
	}
	// A stale session snapshot cannot erase a retirement written through update.
	f.n.state.Put(receipt.SessionID, saved)
	current, _ := f.n.state.Get(receipt.SessionID)
	if !current.SegmentRetired {
		t.Fatal("stale snapshot cleared retirement")
	}
	if _, err = nodeCall(t, f.n, "assistant.segment.restore", map[string]any{"session_id": receipt.SessionID}); err != nil {
		t.Fatal(err)
	}
	current, _ = f.n.state.Get(receipt.SessionID)
	if current.SegmentRetired {
		t.Fatal("forward rollback did not restore source")
	}
	answer, err := f.n.assistantSegment(ctx, "assistant.segment.receipt", json.RawMessage(`{"operation_id":"unknown-after-restart"}`))
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(answer)
	if !strings.Contains(string(data), `"unknown":true`) {
		t.Fatalf("missing receipt was treated as safe to retry: %s", data)
	}
}

func TestSegmentRetirementWaitsForRuntimeApprovalToSettle(t *testing.T) {
	n, hub := runtimeNode(t)
	assistantHub(hub)
	host := dialRuntime(t, n, assistantRuntimeHello())
	id := startedAssistant(t, n, host)
	for _, status := range []string{proto.StatusBlocked, proto.StatusIdle} {
		if err := host.peer.Notify("runtime.sessions", map[string]any{"sessions": []proto.Session{{SessionID: id, Status: status}}}); err != nil {
			t.Fatal(err)
		}
		waitFor(t, "runtime status", func() bool { return listed(t, n)[id].Status == status })
		_, err := nodeCall(t, n, "assistant.segment.retire", map[string]any{"session_id": id})
		if status == proto.StatusBlocked {
			var refused *rpc.Error
			if !errors.As(err, &refused) || refused.Code != assistantwire.CodeConversationBusy {
				t.Fatalf("pending approval was retired: %v", err)
			}
			if st, _ := n.state.Get(id); st.SegmentRetired {
				t.Fatal("busy refusal changed authority")
			}
		} else if err != nil {
			t.Fatal(err)
		}
	}
}

func TestSegmentCheckKeepsRuntimeIdentitySeparateWithoutStartingItsCLI(t *testing.T) {
	n, _ := runtimeNode(t)
	hello := assistantRuntimeHello()
	hello["agent"] = "claude"
	runtime := dialRuntime(t, n, hello)
	raw, err := nodeCall(t, n, "assistant.segment.check", map[string]any{"launcher": "dsh"})
	if err != nil {
		t.Fatal(err)
	}
	var target struct {
		Engine     string `json:"engine"`
		Registered bool   `json:"registered"`
	}
	if json.Unmarshal(raw, &target) != nil || target.Engine != "claude|runtime:dsh" || !target.Registered {
		t.Fatalf("runtime contract: %s", raw)
	}
	native, err := nodeCall(t, n, "assistant.segment.check", map[string]any{"launcher": "claude"})
	if err != nil || strings.Contains(string(native), target.Engine) {
		t.Fatalf("native and runtime collapsed: %s %v", native, err)
	}
	if len(runtime.got("session.start")) != 0 || len(runtime.got("session.send")) != 0 {
		t.Fatal("checking execution identity started or sent a turn")
	}
}

func TestSegmentAdmissionFencesLateDispatch(t *testing.T) {
	n, _ := testNode(t)
	n.dir = t.TempDir()
	p := map[string]any{"session_id": "side-chat", "client_msg_id": "owner", "reserve_dispatch": true}
	raw, err := nodeCall(t, n, "assistant.segment.input", p)
	var grant struct {
		Token string `json:"dispatch_id"`
	}
	if err != nil || json.Unmarshal(raw, &grant) != nil || grant.Token == "" {
		t.Fatalf("admission: %s %v", raw, err)
	}
	delete(p, "reserve_dispatch")
	p["dispatch_id"] = grant.Token
	raw, err = nodeCall(t, n, "assistant.segment.input", p)
	if err != nil || !strings.Contains(string(raw), `"undispatched":true`) {
		t.Fatalf("fence: %s %v", raw, err)
	}
	p["text"] = "late"
	if _, err = nodeCall(t, n, "assistant.send", p); err == nil {
		t.Fatal("late dispatch crossed the receipt fence")
	}
}

func TestSegmentAdmissionRetainsStartAfterLostReply(t *testing.T) {
	n, _ := testNode(t)
	n.dir = t.TempDir()
	// The start completed before the manager received the result. Only the
	// admission journal is available to the replacement connection below.
	n.state.Put("fresh", sessions.Record{SegmentOperation: "start"})
	p := map[string]any{"operation_id": "start", "reserve_dispatch": true}
	raw, err := nodeCall(t, n, "assistant.segment.receipt", p)
	var grant struct {
		Dispatch string `json:"dispatch_id"`
	}
	if err != nil || json.Unmarshal(raw, &grant) != nil || grant.Dispatch == "" {
		t.Fatalf("grant: %s %v", raw, err)
	}
	delete(p, "reserve_dispatch")
	p["dispatch_id"] = grant.Dispatch
	raw, err = nodeCall(t, n, "assistant.segment.prepare", p)
	if err != nil {
		t.Fatal(err)
	}
	recovered, _ := testNode(t)
	recovered.dir = n.dir
	for _, method := range []string{"assistant.segment.receipt", "assistant.segment.prepare"} {
		got, err := nodeCall(t, recovered, method, p)
		var receipt struct {
			Session  string `json:"session_id"`
			Prepared bool
		}
		if err != nil || json.Unmarshal(got, &receipt) != nil || !receipt.Prepared || receipt.Session == "" || !strings.Contains(string(raw), receipt.Session) {
			t.Fatalf("recovery: %s %v, original %s", got, err, raw)
		}
	}
}
