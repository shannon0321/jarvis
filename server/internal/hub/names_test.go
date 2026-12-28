package hub

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/identity"
)

// An assistant's name is held to the one name rule. The roster marks an entry that has no name of its own, the
// manager hears its name in its hello, and again after a rename.
func TestAnAssistantsNameInTheRosterAndTheHello(t *testing.T) {
	h, srv, _ := managersHub(t)
	tok := busToken(t, h, assistantwire.AssistantID, identity.DefaultAssistantName)
	f := startService(t, srv, tok, "manager.hello", map[string]any{"id": "assistant"})
	var hello assistantwire.Hello
	f.hello(t, &hello)
	if hello.AssistantName != "" {
		t.Fatalf("the placeholder is a name: %q", hello.AssistantName)
	}
	entry := func(id string) managerInfo {
		t.Helper()
		var list managersReply
		managersDo(t, h, srv, "GET", "/api/v1/managers", nil, &list)
		m, ok := list.find(id)
		if !ok {
			t.Fatalf("no manager %s: %+v", id, list)
		}
		return m
	}
	if m := entry(assistantwire.AssistantID); !m.Unnamed {
		t.Fatalf("the placeholder's entry: %+v", m)
	}

	type refusal struct{ Error, Code string }
	refuses := func(method, path, name, code string) {
		t.Helper()
		var out refusal
		status := managersDo(t, h, srv, method, path, map[string]any{"name": name}, &out)
		if status != 400 || out.Code != code {
			t.Fatalf("%s %s %q: %d %+v", method, path, name, status, out)
		}
		// The app's name is refused in the typed word's own case.
		if code == identity.CodeReservedName && !strings.Contains(out.Error, strings.TrimSpace(name)) {
			t.Fatalf("the refusal does not repeat %q: %s", name, out.Error)
		}
	}
	assistant := "/api/v1/managers/" + assistantwire.AssistantID
	for _, path := range []struct{ method, path string }{{"POST", "/api/v1/managers"}, {"PATCH", assistant}} {
		refuses(path.method, path.path, " pERSONA ", identity.CodeReservedName)
		refuses(path.method, path.path, "  ", identity.CodeBadName)
		refuses(path.method, path.path, strings.Repeat("a", 41), identity.CodeBadName)
		refuses(path.method, path.path, "a\u202eb", identity.CodeBadName)
	}

	// A rename reaches the manager as a new hello, and the roster no longer marks it.
	if status := managersDo(t, h, srv, "PATCH", assistant, map[string]any{"name": " Friday "}, nil); status != 200 {
		t.Fatalf("rename: %d", status)
	}
	var got assistantwire.Hello
	e := f.event(t, assistantwire.EventUpdated+" ")
	if err := json.Unmarshal([]byte(strings.TrimPrefix(e, assistantwire.EventUpdated+" ")), &got); err != nil || got.AssistantName != "Friday" {
		t.Fatalf("manager.updated: %+v %v", got, err)
	}
	if m := entry(assistantwire.AssistantID); m.Name != "Friday" || m.Unnamed {
		t.Fatalf("renamed: %+v", m)
	}
	// Choosing the placeholder is allowed and counts as not named.
	if status := managersDo(t, h, srv, "PATCH", assistant, map[string]any{"name": identity.DefaultAssistantName}, nil); status != 200 {
		t.Fatalf("rename: %d", status)
	}
	if m, hello := entry(assistantwire.AssistantID), h.assistantHelloFor(context.Background(), assistantwire.AssistantID); !m.Unnamed || hello.AssistantName != "" {
		t.Fatalf("the placeholder chosen: %+v, hello %q", m, hello.AssistantName)
	}

	// An assistant that has the app's name from before keeps working and keeps it until it is renamed.
	busToken(t, h, "m-abc123", "Persona")
	if m := entry("m-abc123"); m.Name != "Persona" || !m.Unnamed {
		t.Fatalf("an old name: %+v", m)
	}
	if status := managersDo(t, h, srv, "PATCH", "/api/v1/managers/m-abc123", map[string]any{"default": true}, nil); status != 200 {
		t.Fatalf("another change to it: %d", status)
	}
	var made struct {
		Manager managerInfo `json:"manager"`
	}
	if status := managersDo(t, h, srv, "POST", "/api/v1/managers", map[string]any{"name": "Kira"}, &made); status != 201 || made.Manager.Unnamed {
		t.Fatalf("a new one: %d %+v", status, made)
	}
}

// "From now on you are Kira": persona_settings' assistant.name renames the calling manager in the roster.
func TestTheOwnerCanJustSayTheAssistantsName(t *testing.T) {
	h, srv, _ := managersHub(t)
	tok := busToken(t, h, assistantwire.AssistantID, identity.DefaultAssistantName)
	f := startService(t, srv, tok, "manager.hello", map[string]any{"id": "assistant"})
	var hello assistantwire.Hello
	f.hello(t, &hello)
	m := &Machine{cfg: MachineConfig{ID: "box"}, hub: h}
	call := func(args string) (string, error) {
		return h.toolPersonaSettings(context.Background(), assistantwire.AssistantID, m, "s1", json.RawMessage(args), nil)
	}
	if out, err := call(`{"action":"get","key":"assistant.name"}`); err != nil || out != "(none)" {
		t.Fatalf("get: %q %v", out, err)
	}
	for _, value := range []string{`"persona"`, `""`, `"a\u202eb"`, `7`} {
		if out, err := call(`{"action":"set","key":"assistant.name","value":` + value + `}`); err == nil {
			t.Errorf("%s was taken: %q", value, out)
		}
	}
	out, err := call(`{"action":"set","key":"assistant.name","value":" Kira "}`)
	if err != nil || out != "assistant.name: (none) → Kira" {
		t.Fatalf("set: %q %v", out, err)
	}
	var got assistantwire.Hello
	e := f.event(t, assistantwire.EventUpdated+" ")
	if err := json.Unmarshal([]byte(strings.TrimPrefix(e, assistantwire.EventUpdated+" ")), &got); err != nil || got.AssistantName != "Kira" {
		t.Fatalf("manager.updated: %+v %v", got, err)
	}
	if out, err := call(`{"action":"get","key":"assistant.name"}`); err != nil || out != "Kira" {
		t.Fatalf("get: %q %v", out, err)
	}
	if out, err := call(`{"action":"set","key":"assistant.name","value":"Kira"}`); err != nil || !strings.Contains(out, "already has that value") {
		t.Fatalf("set again: %q %v", out, err)
	}
	// The list names it with its value.
	var listed bool
	for _, s := range h.selfSettings(assistantwire.AssistantID) {
		if s.Key == "assistant.name" {
			listed = s.Current(context.Background()) == "Kira" && s.Title != "" && strings.Join(s.Actions(), ",") == "get,set"
		}
	}
	if !listed {
		t.Fatal("assistant.name is not among the hub's settings with its value")
	}
}
