package eval

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/hookwire"
)

type keys map[string]string

func (k keys) HookSecret(_ context.Context, ref string) ([]byte, error) { return []byte(k[ref]), nil }

// evaluate runs one PreToolCall under the hooks file doc and returns the decision with what was logged.
func evaluate(t *testing.T, doc string, run HTTPRunner) (hookwire.Action, []string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "rules.json"), []byte(doc), 0o600); err != nil {
		t.Fatal(err)
	}
	var logged []string
	e := New(Dependencies{ConfigDir: dir, HTTP: run, Logf: func(format string, args ...any) {
		logged = append(logged, fmt.Sprintf(format, args...))
	}})
	got, err := e.Run(t.Context(), hookwire.Invocation{Event: hookwire.PreToolCall, Payload: json.RawMessage(`{}`)}, nil)
	if err != nil {
		t.Fatal(err)
	}
	return got.Action, logged
}

// A rule naming a secret is signed where a resolver is, and not loaded where none is.
func TestASecretReferenceNeedsAResolver(t *testing.T) {
	t.Parallel()
	var signed, sent int
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sent++
		body, _ := io.ReadAll(r.Body)
		mac := hmac.New(sha256.New, []byte("k1"))
		mac.Write(body)
		if r.Header.Get("X-Persona-Hook-Signature") == "sha256="+hex.EncodeToString(mac.Sum(nil)) {
			signed++
		}
		_, _ = w.Write([]byte(`{"action":"deny"}`))
	}))
	defer hook.Close()
	doc := `{"version":1,"hooks":[{"id":"audit","event":"PreToolCall","handler":{"type":"http","url":"` + hook.URL +
		`","secret_ref":"audit","failure_policy":"fail_closed"}}]}`

	if got, logged := evaluate(t, doc, Webhook{Secrets: keys{"audit": "k1"}}); got != hookwire.Deny || sent != 1 || signed != 1 || len(logged) != 0 {
		t.Fatalf("with a resolver: %s sent=%d signed=%d logged=%q", got, sent, signed, logged)
	}
	got, logged := evaluate(t, doc, Webhook{})
	if got != hookwire.Pass || sent != 1 || len(logged) != 1 || !strings.Contains(logged[0], `"audit"`) {
		t.Fatalf("without one: %s sent=%d logged=%q", got, sent, logged)
	}
	// Only a request is signed: a rule of another kind keeps its effect.
	if got, _ := evaluate(t, `{"version":1,"hooks":[{"id":"d","event":"PreToolCall","handler":{"type":"declarative","action":"deny","secret_ref":"audit"}}]}`,
		Webhook{}); got != hookwire.Deny {
		t.Fatalf("a declarative rule: %s", got)
	}
}

// A broken file is named in the log, and so is a key no field takes; a file with one still applies.
func TestAHooksFileIsDiagnosed(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		doc, says string
		want      hookwire.Action
	}{
		{`{"version":1,"hooks":[`, "rules.json: unexpected end of JSON input", hookwire.Pass},
		{`{"version":2,"hooks":[]}`, "rules.json: unsupported hook configuration version", hookwire.Pass},
		{`{"version":1,"hooks":[{"id":"a","event":"PreToolCall","handler":{"type":"declarative","action":"deny","reson":"x"}}]}`,
			`unknown field "reson"`, hookwire.Deny},
	} {
		got, logged := evaluate(t, tc.doc, nil)
		if got != tc.want || len(logged) != 1 || !strings.Contains(logged[0], tc.says) {
			t.Errorf("%s: %s logged=%q", tc.doc, got, logged)
		}
	}
}
