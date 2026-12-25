package extmgr

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/connector"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A connector's write through the hub asks with the card it has (tool, summary, arguments), and a declined write is
// not done.
func TestConnectorWriteAsksWithItsCard(t *testing.T) {
	h := newTestManager(t)
	c := &exampleConnector{}
	h.connectors = connector.NewRegistry(nil)
	if err := h.addConnector(c); err != nil {
		t.Fatal(err)
	}
	hubOf(h).answer = func(proto.Interaction) proto.Resolution { return proto.Resolution{Allow: new(false)} }
	args := json.RawMessage(`{"repo":"example-org/example-repo","number":12,"body":"示例回复"}`)
	r := h.callConnector(context.Background(), asker{machine: "box"}, "example_comment", args)
	ix := hubOf(h).asked()
	if len(ix) != 1 || ix[0].ToolName != "example_comment" || !strings.HasPrefix(ix[0].Summary, "评论 example-org/example-repo#12：示例回复") || string(ix[0].ToolInput) != string(args) || ix[0].MachineID != "box" {
		t.Fatalf("card %+v", ix)
	}
	if !r.IsError || len(c.commented) != 0 {
		t.Fatalf("declined but done: %+v %v", r, c.commented)
	}
}

// A connector's write the assistant asks for is a card of its conversation, as a hook's is: the clients show a card in
// the chat of its session, and one with none only in "Needs you" (#2558). The user's own in a connector's thread has
// none. (The hub hands the agent's mcp.call here as extensions.hub_call connector_tool.)
func TestConnectorCardsBelongToTheCallingConversation(t *testing.T) {
	h := newTestManager(t)
	h.connectors = connector.NewRegistry(nil)
	if err := h.addConnector(&exampleConnector{}); err != nil {
		t.Fatal(err)
	}
	deny := false
	hubOf(h).answer = func(proto.Interaction) proto.Resolution { return proto.Resolution{Allow: &deny} }
	args := json.RawMessage(`{"repo":"example-org/example-repo","number":12,"body":"t"}`)
	params, _ := json.Marshal(map[string]any{"name": "example_comment", "arguments": args, "assistant": true, "machine_id": "box", "session_id": "conv1"})
	if _, err := testHubCall(context.Background(), h, hubConnectorTool, params); err != nil {
		t.Fatal(err)
	}
	ix := hubOf(h).asked()
	if len(ix) != 1 || ix[0].MachineID != "box" || ix[0].SessionID != "conv1" {
		t.Fatalf("card %+v, want one of box/conv1", ix)
	}
}

// The caller of a connector's write going away (the assistant's turn stopped: the node cancels the call, #2597)
// withdraws its card: allowing it afterwards must not run the write.
func TestAConnectorCardEndsWithItsCall(t *testing.T) {
	h := newTestManager(t)
	c := &exampleConnector{}
	h.connectors = connector.NewRegistry(nil)
	if err := h.addConnector(c); err != nil {
		t.Fatal(err)
	}
	held := make(chan struct{})
	allow := true
	hubOf(h).answer = func(proto.Interaction) proto.Resolution { <-held; return proto.Resolution{Allow: &allow} }
	defer close(held)
	args := json.RawMessage(`{"repo":"example-org/example-repo","number":12,"body":"t"}`)
	params, _ := json.Marshal(map[string]any{"name": "example_comment", "arguments": args, "assistant": true, "machine_id": "box", "session_id": "conv1"})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan any, 1)
	go func() {
		out, _ := testHubCall(ctx, h, hubConnectorTool, params)
		done <- out
	}()
	for i := 0; i < 500 && len(hubOf(h).asked()) == 0; i++ {
		time.Sleep(5 * time.Millisecond)
	}
	if len(hubOf(h).asked()) != 1 {
		t.Fatalf("cards %+v", hubOf(h).asked())
	}
	cancel()
	select {
	case out := <-done:
		b, _ := json.Marshal(out)
		var r struct {
			Result proto.ToolResult `json:"result"`
		}
		_ = json.Unmarshal(b, &r)
		if !r.Result.IsError {
			t.Fatalf("a call nobody waits for went through: %s", b)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the call did not end with its caller")
	}
	hubOf(h).mu.Lock()
	withdrawn := len(hubOf(h).withdrawn)
	hubOf(h).mu.Unlock()
	if withdrawn != 1 {
		t.Fatal("the card stayed")
	}
	time.Sleep(50 * time.Millisecond)
	if len(c.commented) != 0 {
		t.Fatalf("done after its caller went away: %v", c.commented)
	}
}
