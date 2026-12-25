package hubcli

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/clitext"
)

const testMintMaster = "local-test-administrator"

func TestTokenCreateDistinguishesFlagErrorsFromHelp(t *testing.T) {
	emptyHome(t)
	for _, flagArgs := range [][]string{{"--unknown"}, {"--scope"}} {
		var stdout, stderr bytes.Buffer
		err := tokenCommand(t.Context(), append([]string{"create"}, flagArgs...), &stdout, &stderr)
		var usage clitext.UsageError
		if !errors.As(err, &usage) || !strings.Contains(string(usage), "--out-file") || stderr.Len() == 0 {
			t.Fatalf("%v: expected usage error and flag diagnostics, got %v", flagArgs, err)
		}
	}
	var stdout, stderr bytes.Buffer
	err := tokenCommand(t.Context(), []string{"create", "-h"}, &stdout, &stderr)
	if !errors.Is(err, flag.ErrHelp) || !strings.Contains(stderr.String(), "-out-file") {
		t.Fatalf("expected flag help, got %v", err)
	}
}

func tokenTestHub(t *testing.T, handler http.HandlerFunc) {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+testMintMaster {
			t.Error("command did not use local administrator authentication")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		handler(w, r)
	}))
	t.Cleanup(server.Close)
	home := t.TempDir()
	t.Setenv("PERSONA_HOME", home)
	t.Setenv("PERSONA_TOKEN", "")
	t.Setenv("PERSONA_LISTEN", "")
	cfg, err := json.Marshal(map[string]string{"listen": server.Listener.Addr().String(), "token": testMintMaster})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "hub.json"), cfg, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestTokenCreateWritesPrivateJSONWithoutPrintingTheSecret(t *testing.T) {
	issued := issuedToken{ID: "dev_001122334455", Token: "example-device-credential", Name: "Ticket radar", Role: "scoped",
		Scopes: []string{"decisions.write", "inbox.ingest", "outbox.dispatch:ticket-radar"}}
	var calls atomic.Int32
	tokenTestHub(t, func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var req struct {
			Name, Kind string
			Scopes     []string
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || req.Name != issued.Name || req.Kind != "other" ||
			!slices.Equal(req.Scopes, issued.Scopes) || r.Method != http.MethodPost || r.URL.Path != deviceTokensPath {
			t.Error("create sent the wrong token request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(issued)
	})
	path := filepath.Join(t.TempDir(), "credential.json")
	args := []string{"create", "--name", issued.Name, "--scope", issued.Scopes[0], "--scope", issued.Scopes[1],
		"--scope", issued.Scopes[2], "--out-file", path}
	var stdout, stderr bytes.Buffer
	if err := tokenCommand(t.Context(), args, &stdout, &stderr); err != nil {
		t.Fatal(err)
	}
	stat, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && stat.Mode().Perm() != 0600 {
		t.Fatalf("credential's permission is %04o, want 0600", stat.Mode().Perm())
	}
	body, err := os.ReadFile(path)
	var saved issuedToken
	if err != nil || json.Unmarshal(body, &saved) != nil || saved.Token != issued.Token ||
		saved.ID != issued.ID || saved.Role != issued.Role || saved.Name != issued.Name || !slices.Equal(saved.Scopes, issued.Scopes) {
		t.Fatal("file does not contain the issued credential")
	}
	if bytes.Contains(stdout.Bytes(), []byte(issued.Token)) || bytes.Contains(stderr.Bytes(), []byte(issued.Token)) ||
		!strings.Contains(stdout.String(), issued.ID) || !strings.Contains(stdout.String(), strings.Join(issued.Scopes, ", ")) {
		t.Fatal("terminal output was not a secret-free grant summary")
	}
	if err := tokenCommand(t.Context(), args, &stdout, &stderr); err == nil || calls.Load() != 1 {
		t.Fatal("existing output file should be refused before minting")
	}
}

func TestTokenCreateRevokesAFileCollisionOrUnexpectedGrant(t *testing.T) {
	for _, collide := range []bool{false, true} {
		name := "hub returns a full token"
		if collide {
			name = "output path appears during issuance"
		}
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "credential.json")
			issued := issuedToken{ID: "dev_001122334455", Token: "example-device-credential", Role: "full"}
			if collide {
				issued.Role, issued.Scopes = "scoped", []string{"decisions.write"}
			}
			var revoked atomic.Bool
			tokenTestHub(t, func(w http.ResponseWriter, r *http.Request) {
				switch {
				case r.Method == http.MethodPost && r.URL.Path == deviceTokensPath:
					if collide {
						if err := os.WriteFile(path, []byte("existing content"), 0600); err != nil {
							t.Error(err)
							w.WriteHeader(http.StatusInternalServerError)
							return
						}
					}
					_ = json.NewEncoder(w).Encode(issued)
				case r.Method == http.MethodDelete && r.URL.Path == deviceTokensPath+"/"+issued.ID:
					revoked.Store(true)
					w.WriteHeader(http.StatusOK)
				default:
					w.WriteHeader(http.StatusNotFound)
				}
			})
			var stdout bytes.Buffer
			err := tokenCommand(t.Context(), []string{"create", "--name", "Example", "--scope", "decisions.write", "--out-file", path},
				&stdout, &stdout)
			if err == nil || !revoked.Load() || stdout.Len() != 0 || strings.Contains(err.Error(), issued.Token) {
				t.Fatal("failed create did not revoke privately")
			}
			files, err := os.ReadDir(dir)
			if err != nil {
				t.Fatal(err)
			}
			if !collide && len(files) != 0 {
				t.Fatal("unexpected grant left a file")
			}
			if collide {
				body, err := os.ReadFile(path)
				if err != nil || string(body) != "existing content" || len(files) != 1 {
					t.Fatal("file collision replaced the destination or left a temporary file")
				}
			}
		})
	}
}
