package claude

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestToolSummary(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  string
	}{
		{"Bash", `{"command":"ls -la","description":"list"}`, "ls -la"},
		{"Read", `{"file_path":"/tmp/a.go"}`, "/tmp/a.go"},
		{"Edit", `{"file_path":"/tmp/b.go","old_string":"x"}`, "/tmp/b.go"},
		{"Write", `{"file_path":"/tmp/c.go","content":"..."}`, "/tmp/c.go"},
		{"NotebookEdit", `{"notebook_path":"/tmp/n.ipynb"}`, "/tmp/n.ipynb"},
		{"WebFetch", `{"url":"https://example.com","prompt":"hi"}`, "https://example.com"},
		{"WebSearch", `{"query":"golang io.Pipe"}`, "golang io.Pipe"},
		{"mcp__persona__mail_send", `{"description":"send mail"}`, "send mail"},
		{"SomeTool", `{"description":"","path":"/p"}`, "/p"},
		{"SomeTool", `{"other":"value"}`, "other: value"},
		{"Bash", ``, "Bash"},
		{"Edit", `{}`, "Edit"},
	}
	for _, c := range cases {
		if got := ToolSummary(c.name, json.RawMessage([]byte(c.input))); got != c.want {
			t.Fatalf("%s %s: got %q, want %q", c.name, c.input, got, c.want)
		}
	}
}

func TestToolSummaryTruncatesLongInput(t *testing.T) {
	long := strings.Repeat("x", 1000)
	got := ToolSummary("SomeTool", json.RawMessage(`{"payload":"`+long+`"}`))
	if len([]rune(got)) > 201 {
		t.Fatalf("summary too long: %d runes", len([]rune(got)))
	}
	if !strings.HasSuffix(got, "…") {
		t.Fatalf("expected an ellipsis, got %q", got[len(got)-10:])
	}
}

// The summary is a push's body, shown on the lock screen: an argument named like a credential never shows in it,
// however deep it sits (#4734).
func TestToolSummaryHidesCredentials(t *testing.T) {
	cases := []struct {
		input string
		want  string
	}{
		{`{"api_key":"fake-key-123","repo":"demo"}`, "repo: demo"},
		{`{"password":"fake-pass","user":"bob"}`, "user: bob"},
		{`{"API_KEY":"fake-key-123","Repo":"demo"}`, "Repo: demo"},
		{`{"zeta":"z","alpha":"a"}`, "zeta: z"},
		{`{"token":"fake-token","count":3}`, `{"count":3,"token":"***"}`},
		{`{"config":{"Authorization":"Bearer fake","region":"cn"},"n":1}`, `{"config":{"Authorization":"***","region":"cn"},"n":1}`},
		{`{"items":[{"secret":"fake"},{"name":1}],"n":1}`, `{"items":[{"secret":"***"},{"name":1}],"n":1}`},
		{`{"cookie":"fake-cookie"}`, `{"cookie":"***"}`},
		{`{}`, "mcp__x__call"},
	}
	for _, c := range cases {
		got := ToolSummary("mcp__x__call", json.RawMessage(c.input))
		if got != c.want {
			t.Errorf("%s: got %q, want %q", c.input, got, c.want)
		}
		if strings.Contains(got, "fake") {
			t.Errorf("%s: a credential shows: %q", c.input, got)
		}
	}
}
