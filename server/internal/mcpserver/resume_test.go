package mcpserver

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/nodeclient"
)

func swapResume(t *testing.T, dial func(context.Context, any) ([]byte, error)) {
	t.Helper()
	oldDial, oldEvery, oldWait := dialNode, resumeEvery, nodeclient.ResumeWait
	t.Cleanup(func() {
		dialNode, resumeEvery, nodeclient.ResumeWait = oldDial, oldEvery, oldWait
		ledgerNode.Store(false)
	})
	dialNode, resumeEvery, nodeclient.ResumeWait = dial, time.Millisecond, time.Second
}

// A call whose connection broke after it was sent to a ledger node is asked again with the same attempt, marked
// resume, through a gap with no node (the next host starting), and its one answer is returned.
func TestLostCallIsReaskedByItsAttempt(t *testing.T) {
	var asked []map[string]any
	swapResume(t, func(_ context.Context, req any) ([]byte, error) {
		call := req.(map[string]any)
		asked = append(asked, map[string]any{"attempt": call["attempt"], "resume": call["resume"]})
		if len(asked) == 1 {
			return nil, nodeclient.ErrNoNode // the next host is not listening yet
		}
		return []byte(`{"content":[{"type":"text","text":"ok"}],"is_error":false,"call_ledger":true}`), nil
	})
	ledgerNode.Store(true)
	call := map[string]any{"kind": "mcp.call", "attempt": "a-1234567890"}
	line, err := resumeCall(context.Background(), call, nil, errors.New("node closed connection: EOF"))
	if err != nil || string(line) == "" {
		t.Fatalf("resume failed: %v", err)
	}
	if len(asked) != 2 || asked[1]["attempt"] != "a-1234567890" || asked[1]["resume"] != true {
		t.Fatalf("re-asked as %+v", asked)
	}
}

// A node that never said it keeps a ledger is not asked again after the call was sent: it would run it twice.
func TestCallToANodeWithoutLedgerIsNotReasked(t *testing.T) {
	swapResume(t, func(context.Context, any) ([]byte, error) {
		t.Fatal("re-asked a node without a ledger")
		return nil, nil
	})
	lost := errors.New("node closed connection: EOF")
	if _, err := resumeCall(context.Background(), map[string]any{}, nil, lost); !errors.Is(err, lost) {
		t.Fatalf("got %v", err)
	}
}

// A node handing over to a new host answers retry: the call is asked again (nothing ran) until a host answers.
func TestRetryAnswerIsAskedAgain(t *testing.T) {
	n := 0
	swapResume(t, func(context.Context, any) ([]byte, error) {
		n++
		return []byte(`{"content":[],"is_error":false,"call_ledger":true}`), nil
	})
	line, err := resumeCall(context.Background(), map[string]any{}, []byte(`{"retry":true}`), nil)
	if err != nil || n != 1 || string(line) == `{"retry":true}` {
		t.Fatalf("retry answer: n=%d err=%v line=%s", n, err, line)
	}
	if !ledgerNode.Load() {
		t.Fatal("a retry answer did not mark the node as keeping a ledger")
	}
}

// A `personad mcp` that just started learns from its first tools/list that its node keeps a ledger, so its very first
// tool call, lost after it was sent, is asked again instead of failing.
func TestFirstCallOfANewProcessIsReasked(t *testing.T) {
	var asked int
	swapResume(t, func(_ context.Context, req any) ([]byte, error) {
		if req.(map[string]any)["kind"] == "mcp.tools" {
			return []byte(`{"tools":[],"call_ledger":true}`), nil
		}
		asked++
		return []byte(`{"content":[{"type":"text","text":"ok"}],"is_error":false,"call_ledger":true}`), nil
	})
	if ledgerNode.Load() {
		t.Fatal("a new process already took the node for a ledger node")
	}
	if _, err := fetchTools(context.Background(), map[string]any{"kind": "mcp.tools"}); err != nil {
		t.Fatal(err)
	}
	if !ledgerNode.Load() {
		t.Fatal("tools/list did not tell the process its node keeps a ledger")
	}
	call := map[string]any{"kind": "mcp.call", "attempt": "first-1234567890"}
	if _, err := resumeCall(context.Background(), call, nil, errors.New("node closed connection: EOF")); err != nil || asked != 1 || call["resume"] != true {
		t.Fatalf("the first call was not asked again: err=%v asked=%d", err, asked)
	}
}
