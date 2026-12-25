package hub

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// Every send refused with 409 leaves one line that says which one it was and which condition refused it, and nothing
// anyone wrote.
func TestARefusedSendIsLoggedWithoutItsWords(t *testing.T) {
	h := newTestHub(t)
	logs := capturedLog(h)
	refuse := true
	pipeNode(t, h, "box", func(context.Context) error {
		if refuse {
			return &rpc.Error{Code: "input_draft", Message: "private refusal", Data: json.RawMessage(`{"delivered":"none","draft":"private draft"}`)}
		}
		return nil
	})
	const body = `{"text":"private words","client_msg_id":"m-refused"}`
	if code, out := call(t, h.routes(), "POST", sendPath, h.cfg.Token, body); code != http.StatusConflict {
		t.Fatalf("refusal: %d %v", code, out)
	}
	line := lineWith(logs.String(), "send refused: ")
	for _, want := range []string{
		`route="POST /api/v1/sessions/{mid}/{sid}/messages"`, `machine="box"`, `session="s1"`,
		"trace=" + proto.SendTraceID("m-refused"), "status=409", "code=input_draft", "reason=computer,delivered=none", "elapsed_ms=",
	} {
		if !strings.Contains(line, want) {
			t.Errorf("the line lacks %s: %s", want, line)
		}
	}
	if strings.Contains(logs.String(), "private") {
		t.Errorf("words of the message or the refusal are in the log:\n%s", logs.String())
	}

	refuse = false
	logs.Reset()
	if code, _ := call(t, h.routes(), "POST", sendPath, h.cfg.Token, body); code != http.StatusOK || strings.Contains(logs.String(), "send refused") {
		t.Fatalf("a send that went: %d\n%s", code, logs.String())
	}
}

func lineWith(logs, part string) string {
	for line := range strings.Lines(logs) {
		if strings.Contains(line, part) {
			return line
		}
	}
	return ""
}

// The main chat's sends that go to the manager are logged the same way, from the manager's own answer. A value that is
// not one plain word stays out.
func TestARelayedRefusalIsLogged(t *testing.T) {
	h := newTestHub(t)
	logs := capturedLog(h)
	mux := http.NewServeMux()
	mux.HandleFunc("POST /api/v1/assistant/conversations/{id}/route", h.logSendRefusals(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusConflict)
		_, _ = io.WriteString(w, `{"code":"agent_mismatch","error":"private words","agent":"claude","state":"private state words","retryable":true}`)
	}))
	r := httptest.NewRequest(http.MethodPost, "/api/v1/assistant/conversations/main-1/route", strings.NewReader("{}"))
	r.Header.Set("X-Persona-Op-Id", "OP-1")
	mux.ServeHTTP(httptest.NewRecorder(), r)
	line := logs.String()
	for _, want := range []string{`session="main-1"`, "trace=" + proto.SendTraceID("op-1"), "code=agent_mismatch", "reason=admission,agent=claude,retryable=true "} {
		if !strings.Contains(line, want) {
			t.Errorf("the line lacks %s: %s", want, line)
		}
	}
	if strings.Contains(line, "private") {
		t.Errorf("words in the log: %s", line)
	}
}
