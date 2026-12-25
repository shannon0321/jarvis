package hubcli

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/clitext"
)

const leaseToken = "lease-credential-secret"

// pairHub is a hub that answers the pairing route with the next answer and records what it was sent.
func pairHub(t *testing.T, answers ...string) (*httptest.Server, *atomic.Int32, *[]map[string]string) {
	t.Helper()
	var calls atomic.Int32
	var bodies []map[string]string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := int(calls.Add(1))
		if r.Method != http.MethodPost || r.URL.Path != "/api/v1/a2a/lease/lab/pairing" {
			t.Errorf("request %s %s", r.Method, r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer "+leaseToken {
			t.Errorf("the command sent %q, not the lease credential", got)
		}
		raw, _ := io.ReadAll(r.Body)
		var body map[string]string
		_ = json.Unmarshal(raw, &body)
		bodies = append(bodies, body)
		answer := answers[min(n, len(answers))-1]
		status, payload, _ := strings.Cut(answer, " ")
		if status != "200" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(map[string]int{"403": 403, "429": 429}[status])
		}
		_, _ = w.Write([]byte(payload))
	}))
	t.Cleanup(server.Close)
	return server, &calls, &bodies
}

// pairHome is a home whose hub configuration holds an administrator token the command must never use.
func pairHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("PERSONA_HOME", home)
	t.Setenv("PERSONA_TOKEN", "")
	t.Setenv("PERSONA_HUB_URL", "")
	cfg := `{"listen":"127.0.0.1:1","token":"administrator-token"}`
	if err := os.WriteFile(filepath.Join(home, "hub.json"), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	return home
}

func credentialFile(t *testing.T, dir, content string) string {
	t.Helper()
	path := filepath.Join(dir, "lease.json")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestA2APairAsksWithTheLeaseCredentialAlone(t *testing.T) {
	home := pairHome(t)
	server, calls, bodies := pairHub(t,
		`200 {"peer_id":"lab","state":"pending_approval","expires_at":"2026-12-11T12:00:00Z"}`,
		`200 {"peer_id":"lab","state":"pending_approval","duplicate":true,"expires_at":"2026-12-11T12:00:00Z"}`,
		`200 {"peer_id":"lab","state":"registered"}`)
	file := credentialFile(t, home, `{"id":"dev_0123456789ab","token":"`+leaseToken+`","name":"lab","role":"scoped","scopes":["a2a.lease:lab"]}`)

	var outs []string
	for range 3 {
		var stdout, stderr bytes.Buffer
		err := a2aPairCommand(t.Context(), []string{"--token-file", file, "--hub", server.URL, "--name", " Lab runner ", "--description", "Nightly checks"}, &stdout, &stderr)
		if err != nil {
			t.Fatalf("a2a-pair: %v (%s)", err, stderr.String())
		}
		outs = append(outs, stdout.String())
	}
	if calls.Load() != 3 {
		t.Fatalf("calls: %d", calls.Load())
	}
	if got := (*bodies)[0]; got["name"] != "Lab runner" || got["description"] != "Nightly checks" {
		t.Fatalf("body: %v", got)
	}
	if !strings.Contains(outs[0], "lab") || !strings.Contains(outs[0], "2026-12-11 12:00 UTC") || outs[0] == outs[1] {
		t.Fatalf("pending answers: %q %q", outs[0], outs[1])
	}
	if !strings.Contains(outs[2], "lab") || strings.Contains(outs[2], "2026") {
		t.Fatalf("registered answer: %q", outs[2])
	}

	// a file with the token alone works with --peer, and the address may come from PERSONA_HUB_URL
	t.Setenv("PERSONA_HUB_URL", server.URL)
	raw := credentialFile(t, t.TempDir(), leaseToken+"\n")
	var stdout bytes.Buffer
	if err := a2aPairCommand(t.Context(), []string{"--token-file", raw, "--peer", "lab"}, &stdout, io.Discard); err != nil {
		t.Fatalf("raw token: %v", err)
	}
	if got := (*bodies)[3]; len(got) != 0 {
		t.Fatalf("no name or description means an empty request: %v", got)
	}
}

func TestA2APairRefusesAnythingButOneLeaseScopeBeforeCallingTheHub(t *testing.T) {
	home := pairHome(t)
	server, calls, _ := pairHub(t, `200 {}`)
	for name, tc := range map[string]struct {
		content string
		args    []string
	}{
		"two scopes":        {`{"token":"` + leaseToken + `","role":"scoped","scopes":["a2a.lease:lab","a2a.callback:lab"]}`, nil},
		"another scope":     {`{"token":"` + leaseToken + `","role":"scoped","scopes":["inbox.ingest"]}`, nil},
		"bare lease scope":  {`{"token":"` + leaseToken + `","role":"scoped","scopes":["a2a.lease"]}`, nil},
		"no token":          {`{"role":"scoped","scopes":["a2a.lease:lab"]}`, nil},
		"another peer":      {`{"token":"` + leaseToken + `","role":"scoped","scopes":["a2a.lease:lab"]}`, []string{"--peer", "other"}},
		"token alone":       {leaseToken, nil},
		"token with spaces": {"two words", []string{"--peer", "lab"}},
		"invalid peer":      {leaseToken, []string{"--peer", "Lab!"}},
	} {
		file := credentialFile(t, t.TempDir(), tc.content)
		args := append([]string{"--token-file", file, "--hub", server.URL}, tc.args...)
		if err := a2aPairCommand(t.Context(), args, io.Discard, io.Discard); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	file := credentialFile(t, home, `{"token":"`+leaseToken+`","role":"scoped","scopes":["a2a.lease:lab"]}`)
	if err := a2aPairCommand(t.Context(), []string{"--token-file", file, "--hub", "http://hub.example.com"}, io.Discard, io.Discard); err == nil {
		t.Error("a public http hub address was accepted: the token would travel in the clear")
	}
	if calls.Load() != 0 {
		t.Fatalf("a refused credential reached the hub %d times", calls.Load())
	}
}

func TestA2APairReportsARefusalWithoutTheToken(t *testing.T) {
	home := pairHome(t)
	server, _, _ := pairHub(t, `403 {"code":"a2a_forbidden","error":"refused `+leaseToken+`"}`, `429 {"code":"a2a_pairing_limited","error":"later"}`)
	file := credentialFile(t, home, `{"token":"`+leaseToken+`","role":"scoped","scopes":["a2a.lease:lab"]}`)
	for _, status := range []string{"403", "429"} {
		err := a2aPairCommand(t.Context(), []string{"--token-file", file, "--hub", server.URL}, io.Discard, io.Discard)
		if err == nil || !strings.Contains(err.Error(), status) || strings.Contains(err.Error(), leaseToken) {
			t.Fatalf("refusal %s: %v", status, err)
		}
	}
}

func TestA2APairUsageMistakes(t *testing.T) {
	pairHome(t)
	for _, args := range [][]string{{}, {"extra"}, {"help"}, {"--token-file"}, {"--bogus"}, {"--token-file", "f", "positional"}} {
		err := a2aPairCommand(t.Context(), args, io.Discard, io.Discard)
		var usage clitext.UsageError
		if !errors.As(err, &usage) || !strings.Contains(string(usage), "--token-file") {
			t.Errorf("%q: %v, want the usage", args, err)
		}
	}
	// asked for alone, the usage goes to stdout (exit 0), as `token -h`; among other flags, flag's own help
	var stdout bytes.Buffer
	if err := a2aPairCommand(t.Context(), []string{"-h"}, &stdout, io.Discard); err != nil || !strings.Contains(stdout.String(), "--token-file") {
		t.Errorf("-h: %v %q", err, stdout.String())
	}
	if err := a2aPairCommand(t.Context(), []string{"--hub", "x", "-h"}, io.Discard, io.Discard); !errors.Is(err, flag.ErrHelp) {
		t.Errorf("-h among flags: %v", err)
	}
}
