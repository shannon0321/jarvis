package a2aengine

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/a2awire"
)

type memAudit struct {
	mu   sync.Mutex
	recs []AuditRecord
}

func (m *memAudit) Audit(_ context.Context, r AuditRecord) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.recs = append(m.recs, r)
	return nil
}

type fixedClock struct{ t time.Time }

func (c fixedClock) Now() time.Time { return c.t }

func TestTheRedLineReadsEveryKindOfPart(t *testing.T) {
	t.Parallel()
	key := "sk-" + strings.Repeat("Z", 24)
	for _, tc := range []struct {
		name string
		part a2awire.Part
		want string
	}{
		{"plain text", a2awire.TextPart("Please summarize the meeting."), ""},
		{"a key in text", a2awire.TextPart("use " + key), RuleCredential},
		{"a home path", a2awire.TextPart("open /home/dev/.config/app.toml"), RulePath},
		{"a key in data", a2awire.DataPart(json.RawMessage(`{"config":{"token":"` + key + `"}}`)), RuleCredential},
		{"an escaped key in data", a2awire.DataPart(json.RawMessage(`{"t":"sk-Z` + strings.Repeat("Z", 23) + `"}`)), RuleCredential},
		{"a key in a URL", a2awire.URLPart("https://example.com/?k=x&access_token="+strings.Repeat("q", 10), ""), RuleCredential},
		{"a path as a file name", a2awire.Part{Raw: []byte("x"), Filename: "/Users/me/secret.txt"}, RulePath},
		{"a key in raw bytes", a2awire.Part{Raw: []byte("-----BEGIN RSA PRIVATE " + "KEY-----")}, RuleCredential},
		{"a key in part metadata", a2awire.Part{Text: ptr("hi"), Metadata: json.RawMessage(`{"password":"hunter22x"}`)}, RuleCredential},
	} {
		if got := Guard(a2awire.Message{Parts: []a2awire.Part{tc.part}}); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
	if got := Guard(a2awire.Message{Parts: []a2awire.Part{a2awire.TextPart("ok")}, Metadata: json.RawMessage(`{"note":"` + key + `"}`)}); got != RuleCredential {
		t.Errorf("message metadata: %q", got)
	}
}

func ptr(s string) *string { return &s }

func TestTheEngineBlocksAuditsAndDelivers(t *testing.T) {
	t.Parallel()
	audit := &memAudit{}
	delivered := 0
	b := BindingFunc{Kind: a2awire.BindingStandardA2A, Fn: func(context.Context, Envelope) (Outcome, error) {
		delivered++
		return Outcome{State: "accepted", TaskID: "t1"}, nil
	}}
	at := time.Date(2026, 12, 11, 0, 0, 0, 0, time.UTC)
	e := New(Dependencies{Bindings: []Binding{b}, Audit: audit, Clock: fixedClock{at}})
	msg := UserMessage("m1", "", "", "see /Users/me/plan.md", nil, "")
	for _, zone := range []a2awire.TrustZone{a2awire.TrustExternal, a2awire.TrustPaired, ""} { // "" fails safe: outbound
		_, err := e.Dispatch(context.Background(), Envelope{ID: "e-" + string(zone), Binding: a2awire.BindingStandardA2A, TrustZone: zone, Message: msg})
		var blocked *BlockedError
		if !errors.As(err, &blocked) || blocked.Rule != RulePath {
			t.Fatalf("%q: %v", zone, err)
		}
	}
	if delivered != 0 {
		t.Fatal("a blocked envelope was delivered")
	}
	out, err := e.Dispatch(context.Background(), Envelope{ID: "ok", Binding: a2awire.BindingStandardA2A, TrustZone: a2awire.TrustExternal,
		Message: UserMessage("m2", "", "", "hello", json.RawMessage(`{"n":1}`), "paper-search")})
	if err != nil || out.State != "accepted" || delivered != 1 {
		t.Fatalf("deliver: %+v %v", out, err)
	}
	if _, err := e.Dispatch(context.Background(), Envelope{Binding: "carrier-pigeon"}); !errors.Is(err, ErrNoBinding) {
		t.Fatalf("an unknown binding: %v", err)
	}
	if len(audit.recs) != 4 || audit.recs[0].Verdict != RulePath || audit.recs[0].Outcome != "blocked" ||
		audit.recs[3].Outcome != "accepted" || audit.recs[3].TaskID != "t1" || audit.recs[3].Parts != 2 || !audit.recs[3].At.Equal(at) {
		t.Fatalf("audit: %+v", audit.recs)
	}
}

func TestAMessageCarriesItsSkillHintAndInput(t *testing.T) {
	t.Parallel()
	m := UserMessage("m", "ctx", "task", "do it", json.RawMessage(` {"a":1} `), "s1")
	if m.Role != a2awire.RoleUser || len(m.Parts) != 2 || m.Parts[1].Kind() != a2awire.PartData || string(m.Metadata) != `{"skillHint":"s1"}` ||
		m.ContextID != "ctx" || m.TaskID != "task" {
		t.Fatalf("message: %+v", m)
	}
	if m := UserMessage("m", "", "", "x", json.RawMessage(`{}`), ""); len(m.Parts) != 1 || m.Metadata != nil {
		t.Fatalf("no input, no hint: %+v", m)
	}
	if got := PartsText([]a2awire.Part{a2awire.TextPart("a"), a2awire.DataPart(json.RawMessage(`{ "b" : 2 }`)), {Raw: []byte("xyz"), MediaType: "image/png"}}); got != "a\n{\"b\":2}\n[image/png 3 bytes]" {
		t.Fatalf("text: %q", got)
	}
	entry := ProjectSession(Session{Machine: "mac", Session: "s 1"})
	if entry.Address != "mac/s 1" || entry.TrustZone != a2awire.TrustOwner || entry.Card.SupportedInterfaces[0].URL != "persona://session/mac/s%201" {
		t.Fatalf("entry: %+v", entry)
	}
}

func TestAddressesParse(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]a2awire.Address{
		"peer:desk":                     {Peer: "desk"},
		"peer:desk#skill:paper-search":  {Peer: "desk", Skill: "paper-search"},
		"xa2a_0001":                     {Task: "xa2a_0001"},
		"xa2a_0001#artifact:report.txt": {Task: "xa2a_0001", Artifact: "report.txt"},
	} {
		if got, ok := a2awire.ParseAddress(in); !ok || got != want {
			t.Errorf("%s: %+v %v", in, got, ok)
		}
	}
	for _, bad := range []string{"box/s1", "peer:", "xa2a_", "peer:a#b"} {
		if _, ok := a2awire.ParseAddress(bad); ok {
			t.Errorf("%s parsed", bad)
		}
	}
}
