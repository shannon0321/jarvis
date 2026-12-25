package assistant

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistant/githubread"
)

func TestGitHubReadFailureDiagnostics(t *testing.T) {
	t.Setenv("GH_TOKEN", "private-test-token")
	for _, tc := range []struct {
		status          int
		remaining, kind string
	}{
		{403, "10", "permission"},
		{403, "0", "rate_limit"},
		{429, "0", "rate_limit"},
		{503, "10", "upstream"},
		{404, "10", "http"},
		{422, "10", "http"},
	} {
		t.Run(fmt.Sprint(tc.status, tc.remaining), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("X-RateLimit-Remaining", tc.remaining)
				w.Header().Set("X-RateLimit-Reset", "1800000000")
				w.Header().Set("X-GitHub-Request-Id", "ABCD:1234:5678:90AB")
				w.WriteHeader(tc.status)
				fmt.Fprint(w, `{"message":"Access denied private-test-token ghp_secret123 https://private.example/path me@example.com 192.0.2.10 2001:db8::1"}`)
			}))
			defer server.Close()
			g := githubForge{base: server.URL, client: server.Client()}
			err := g.get(context.Background(), "/repos/o/r/issues/9", &struct{}{})
			if err == nil {
				t.Fatal("expected failure")
			}
			text := err.Error()
			for _, want := range []string{fmt.Sprint(tc.status), tc.kind, "Access denied", "X-RateLimit-Remaining=" + tc.remaining, "X-RateLimit-Reset=1800000000", "X-GitHub-Request-Id=ABCD:1234:5678:90AB"} {
				if !strings.Contains(text, want) {
					t.Errorf("missing %q: %s", want, text)
				}
			}
			for _, secret := range []string{"private-test-token", "ghp_secret123", "private.example", "me@example.com", "192.0.2.10", "2001:db8::1"} {
				if strings.Contains(text, secret) {
					t.Errorf("leaked %q", secret)
				}
			}
		})
	}
}

func TestGitHubRetryAfterIsRetained(t *testing.T) {
	resp := &http.Response{
		StatusCode: 429,
		Header:     http.Header{"Retry-After": []string{"120"}, "X-Github-Request-Id": []string{"request-456"}},
		Body:       io.NopCloser(strings.NewReader(`{"message":"secondary rate limit"}`)),
	}
	err := githubread.ResponseError(resp)
	if !strings.Contains(err.Error(), "Retry-After=120") || !strings.Contains(err.Error(), "X-GitHub-Request-Id=request-456") {
		t.Fatalf("missing retry metadata: %v", err)
	}
}
