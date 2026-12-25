package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/githubread"
)

type noAnonymousGitHub struct{ calls int }

func (f *noAnonymousGitHub) RoundTrip(*http.Request) (*http.Response, error) {
	f.calls++
	return nil, fmt.Errorf("anonymous HTTP must not be used")
}

const fakeGitHubCLIVersionScript = `if [ "$1" = "--version" ]; then
printf 'gh version 2.0.0 (2024-01-01)\nhttps://github.com/cli/cli/releases/tag/v2.0.0\n'
exit 0
fi
`

func fakeDeliveryGH(t *testing.T, response string, exit int) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture")
	}
	dir := t.TempDir()
	args := filepath.Join(dir, "args")
	script := "#!/bin/sh\n" + fakeGitHubCLIVersionScript + "printf '%s\\n' \"$@\" > \"$PERSONA_TEST_GH_ARGS\"\n/bin/cat <<'RESPONSE'\n" + response + "\nRESPONSE\n" + fmt.Sprintf("exit %d\n", exit)
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	t.Setenv("PERSONA_TEST_GH_ARGS", args)
	return args
}

func TestGitHubUsesAuthorizedCLIWhenConnectorUnavailable(t *testing.T) {
	argsPath := fakeDeliveryGH(t, "HTTP/2.0 200 OK\nX-RateLimit-Limit: 5000\nTransfer-Encoding: chunked\n\n"+
		`{"state":"closed"}`, 0)
	transport := &noAnonymousGitHub{}
	g := githubForge{base: "https://api.github.com", client: &http.Client{Transport: transport},
		via: func(context.Context, string, any) (bool, error) { return false, nil }}
	state, err := g.IssueState(context.Background(), "o/r", 9)
	if err != nil || state != "closed" || transport.calls != 0 {
		t.Fatalf("authorized route: state=%s error=%v anonymous_calls=%d", state, err, transport.calls)
	}
	args, err := os.ReadFile(argsPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(args) != "api\n--include\n--method\nGET\n--hostname\ngithub.com\n/repos/o/r/issues/9\n" {
		t.Fatalf("not the fixed read-only authenticated CLI request: %q", args)
	}
}

func TestGitHubCLIUnavailableNeverFallsBackAnonymously(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	t.Setenv("GH_TOKEN", "")
	t.Setenv("GITHUB_TOKEN", "")
	transport := &noAnonymousGitHub{}
	g := githubForge{base: "https://api.github.com", client: &http.Client{Transport: transport}}
	_, err := g.IssueState(context.Background(), "o/r", 9)
	if err == nil || !strings.Contains(err.Error(), "no anonymous fallback") || transport.calls != 0 {
		t.Fatalf("unavailable auth: %v anonymous_calls=%d", err, transport.calls)
	}
}

func TestGitHubWithoutCLIUsesExplicitEnvironmentAuthorization(t *testing.T) {
	for _, name := range []string{"GH_TOKEN", "GITHUB_TOKEN"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv("PATH", t.TempDir())
			t.Setenv("GH_TOKEN", "")
			t.Setenv("GITHUB_TOKEN", "")
			t.Setenv(name, "synthetic-test-credential")
			calls := 0
			client := &http.Client{Transport: probeRoundTrip(func(r *http.Request) (*http.Response, error) {
				calls++
				if r.URL.Host != "api.github.com" || r.Method != http.MethodGet ||
					r.Header.Get("Authorization") != "Bearer synthetic-test-credential" {
					t.Fatal("request must use explicit authorization on the fixed GitHub host")
				}
				return &http.Response{StatusCode: 200, Header: make(http.Header),
					Body: io.NopCloser(strings.NewReader(`{"state":"closed"}`))}, nil
			})}
			g := githubForge{base: "https://api.github.com", client: client}
			state, err := g.IssueState(context.Background(), "o/r", 9)
			if err != nil || state != "closed" || calls != 1 {
				t.Fatalf("environment authorization: state=%s error=%v calls=%d", state, err, calls)
			}
		})
	}
}

func TestGitHubCLIFailureRetainsHTTPDiagnostics(t *testing.T) {
	fakeDeliveryGH(t, "HTTP/2.0 403 Forbidden\nX-RateLimit-Limit: 5000\nX-RateLimit-Remaining: 0\n"+
		"X-RateLimit-Resource: core\nX-GitHub-Request-Id: ABCD:1234:5678:90AB\nRetry-After: 120\n\n"+
		`{"message":"API rate limit exceeded for 192.0.2.10"}`, 1)
	var out json.RawMessage
	err := githubread.Get(context.Background(), "/repos/o/r/issues/9", &out)
	if err == nil {
		t.Fatal("accepted a failed CLI request")
	}
	for _, want := range []string{"403", "rate_limit", "API rate limit exceeded", "X-RateLimit-Limit=5000", "X-RateLimit-Remaining=0",
		"X-RateLimit-Resource=core", "X-GitHub-Request-Id=ABCD:1234:5678:90AB", "Retry-After=120"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("missing %q: %v", want, err)
		}
	}
	if strings.Contains(err.Error(), "192.0.2.10") {
		t.Fatalf("leaked client address: %v", err)
	}
}

func TestGitHubCLIAuthenticationFailureDoesNotUseHTTP(t *testing.T) {
	fakeDeliveryGH(t, "", 1)
	t.Setenv("GH_TOKEN", "synthetic-test-credential")
	transport := &noAnonymousGitHub{}
	g := githubForge{base: "https://api.github.com", client: &http.Client{Transport: transport}}
	_, err := g.IssueState(context.Background(), "o/r", 9)
	if err == nil || !strings.Contains(err.Error(), "authenticated GitHub CLI unavailable") || transport.calls != 0 {
		t.Fatalf("authentication failure: %v anonymous_calls=%d", err, transport.calls)
	}
}

func fakeDeliveryGHStderr(t *testing.T, stderrText string, exit int) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture")
	}
	dir := t.TempDir()
	script := "#!/bin/sh\n" + fakeGitHubCLIVersionScript + "/bin/cat >&2 <<'STDERR'\n" + stderrText + "\nSTDERR\n" + fmt.Sprintf("exit %d\n", exit)
	if err := os.WriteFile(filepath.Join(dir, "gh"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
}

func TestGitHubCLINetworkFailureIsNotUnconfigured(t *testing.T) {
	t.Run("transient network errors retain their classification", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			stderr string
		}{
			{"dns", `error connecting to api.github.com: lookup api.github.com: no such host`},
			{"tls", `Post "https://api.github.com/repos/o/r/issues/9": tls: handshake failure`},
			{"proxy", `Get "https://api.github.com/repos/o/r/issues/9": proxyconnect tcp: dial tcp 127.0.0.1:8080: connect: connection refused`},
			{"proxy_auth", `Get "https://api.github.com/repos/o/r/issues/9": proxyconnect tcp: HTTP 407: Proxy Authentication Required`},
			{"proxy_auth_plain", `HTTP 407: Proxy Authentication Required`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				fakeDeliveryGHStderr(t, tc.stderr, 1)
				var out json.RawMessage
				err := githubread.Get(context.Background(), "/repos/o/r/issues/9", &out)
				if err == nil {
					t.Fatal("expected CLI network error")
				}
				if errors.Is(err, githubread.ErrUnconfigured) {
					t.Fatalf("network error wrongly classified as unconfigured: %v", err)
				}

			})
		}
	})

	t.Run("missing auth stderr is classified as unconfigured", func(t *testing.T) {
		fakeDeliveryGHStderr(t, "To get started with GitHub CLI, please run:  gh auth login\nAlternatively, populate the GH_TOKEN environment variable with a GitHub API authentication token.", 4)
		var out json.RawMessage
		err := githubread.Get(context.Background(), "/repos/o/r/issues/9", &out)
		if err == nil || !errors.Is(err, githubread.ErrUnconfigured) {
			t.Fatalf("missing auth stderr = %v, want errors.Is(_, githubread.ErrUnconfigured)", err)
		}
	})
}
