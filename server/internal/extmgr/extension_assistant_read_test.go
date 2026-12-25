package extmgr

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/extension"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// assistant.conversations / assistant.messages (extension_assistant_read.go, #1288): only with assistant.read as
// granted (or the legacy full grant, as for agents.read), forwarded to the manager in assistant.extension_read, which names
// the extension.
func TestExtensionAssistantReadNeedsItsGrant(t *testing.T) {
	h := newTestManager(t)
	granted := extensionSpec(t, h, "example-reader", extension.Permissions{Hub: []string{extension.ScopeAssistantRead}})
	kbOnly := extensionSpec(t, h, "example-kb", extension.Permissions{Hub: []string{extension.ScopeAgentsRead}})
	askOnly := extensionSpec(t, h, "example-ask", extension.Permissions{Hub: []string{extension.ScopeAssistantAsk}})
	full := extensionSpec(t, h, "example-full", extension.Permissions{HubAPI: true})
	var mu sync.Mutex
	var asked []string
	var got []string
	h.opts.Assistant = func(_ context.Context, method string, params json.RawMessage) (json.RawMessage, error) {
		mu.Lock()
		defer mu.Unlock()
		asked = append(asked, method)
		got = append(got, string(params))
		return json.RawMessage(`{"messages":[]}`), nil
	}
	params := json.RawMessage(`{"id":"c1","limit":5}`)
	for name, spec := range map[string]func(context.Context, string, json.RawMessage) (any, error){"agents.read": kbOnly.Handle, "assistant.ask": askOnly.Handle} {
		for _, method := range []string{assistantwire.MethodAssistantConversations, assistantwire.MethodAssistantMessages} {
			_, err := spec(context.Background(), method, params)
			var re *rpc.Error
			if !errors.As(err, &re) || re.Code != extension.CodePermissionDenied || !strings.Contains(string(re.Data), `"assistant.read"`) {
				t.Fatalf("%s %s: %v", name, method, err)
			}
		}
	}
	if len(asked) != 0 {
		t.Fatalf("a denied call reached the manager: %v", asked)
	}
	for _, spec := range []func(context.Context, string, json.RawMessage) (any, error){granted.Handle, full.Handle} {
		if _, err := spec(context.Background(), assistantwire.MethodAssistantMessages, params); err != nil {
			t.Fatal(err)
		}
	}
	// The manager is told which extension reads (#13246): what it is shown follows that extension's trust and grants.
	if len(asked) != 2 || asked[0] != assistantwire.MethodAssistantExtensionRead ||
		got[0] != `{"extension":"example-reader","method":"assistant.messages","params":{"id":"c1","limit":5}}` {
		t.Fatalf("the manager got %v %v", asked, got)
	}
	h.extensions.reg.Get("example-reader").Record.Enabled = false
	if _, err := granted.Handle(context.Background(), assistantwire.MethodAssistantConversations, params); err == nil {
		t.Fatal("a switched-off extension still reads")
	}
}

// assistant.memory: only with assistant.memory.read (assistant.read does not include it), forwarded naming the
// extension.
func TestExtensionAssistantMemoryNeedsItsGrant(t *testing.T) {
	h := newTestManager(t)
	granted := extensionSpec(t, h, "example-memory", extension.Permissions{Hub: []string{extension.ScopeAssistantMemoryRead}})
	reader := extensionSpec(t, h, "example-reader", extension.Permissions{Hub: []string{extension.ScopeAssistantRead, extension.ScopeAgentsRead}})
	var asked []string
	h.opts.Assistant = func(_ context.Context, method string, params json.RawMessage) (json.RawMessage, error) {
		asked = append(asked, method+" "+string(params))
		return json.RawMessage(`{"entries":[]}`), nil
	}
	params := json.RawMessage(`{"include_content":true}`)
	_, err := reader.Handle(context.Background(), assistantwire.MethodAssistantMemory, params)
	var re *rpc.Error
	if !errors.As(err, &re) || re.Code != extension.CodePermissionDenied || !strings.Contains(string(re.Data), `"assistant.memory.read"`) {
		t.Fatalf("assistant.read alone: %v", err)
	}
	if len(asked) != 0 {
		t.Fatalf("a denied call reached the manager: %v", asked)
	}
	if _, err := granted.Handle(context.Background(), assistantwire.MethodAssistantMemory, params); err != nil {
		t.Fatal(err)
	}
	if len(asked) != 1 || asked[0] != `assistant.extension_read {"extension":"example-memory","method":"assistant.memory","params":{"include_content":true}}` {
		t.Fatalf("the manager got %v", asked)
	}
	// The memory grant opens no conversation.
	if _, err := granted.Handle(context.Background(), assistantwire.MethodAssistantMessages, json.RawMessage(`{"id":"c1"}`)); !errors.As(err, &re) || re.Code != extension.CodePermissionDenied {
		t.Fatalf("assistant.messages with the memory grant: %v", err)
	}
}

// An assistant from before assistant.extension_read answers "unknown method": the plain method is asked, as a third
// party's read with no grant.
func TestExtensionAssistantReadFallsBackForAnOlderAssistant(t *testing.T) {
	h := newTestManager(t)
	granted := extensionSpec(t, h, "example-reader", extension.Permissions{Hub: []string{extension.ScopeAssistantRead}})
	var asked []string
	h.opts.Assistant = func(_ context.Context, method string, params json.RawMessage) (json.RawMessage, error) {
		asked = append(asked, method+" "+string(params))
		if method == assistantwire.MethodAssistantExtensionRead {
			return nil, &rpc.Error{Code: extension.CodeUnknownMethod, Message: "unknown method " + method}
		}
		return json.RawMessage(`{"items":[],"total":0}`), nil
	}
	params := json.RawMessage(`{"since":"2026-01-02T00:00:00Z"}`)
	if _, err := granted.Handle(context.Background(), assistantwire.MethodAssistantConversations, params); err != nil {
		t.Fatal(err)
	}
	if len(asked) != 2 || asked[1] != "assistant.conversations "+string(params) {
		t.Fatalf("the manager got %v", asked)
	}
}

func TestExtensionEntriesNeedTheirOwnGrant(t *testing.T) {
	h := newTestManager(t)
	granted := extensionSpec(t, h, "example-entries", extension.Permissions{Hub: []string{extension.ScopeAssistantEntriesRead}})
	memory := extensionSpec(t, h, "example-memory", extension.Permissions{Hub: []string{extension.ScopeAssistantMemoryRead, extension.ScopeAssistantRead}})
	calls := 0
	h.opts.Assistant = func(_ context.Context, method string, p json.RawMessage) (json.RawMessage, error) {
		calls++
		if method != assistantwire.MethodAssistantEntriesList || string(p) != `{"after":"example","by":"user"}` {
			t.Fatalf("forwarded %s %s", method, p)
		}
		return json.RawMessage(`{"entries":[],"after":"example","has_more":false}`), nil
	}
	p := json.RawMessage(`{"after":"example","by":"user"}`)
	_, err := memory.Handle(context.Background(), assistantwire.MethodAssistantEntriesList, p)
	var re *rpc.Error
	if !errors.As(err, &re) || re.Code != extension.CodePermissionDenied || !strings.Contains(string(re.Data), `"assistant.entries.read"`) || calls != 0 {
		t.Fatalf("denied: %v calls=%d", err, calls)
	}
	if _, err := granted.Handle(context.Background(), assistantwire.MethodAssistantEntriesList, p); err != nil || calls != 1 {
		t.Fatalf("granted: %v calls=%d", err, calls)
	}
}
