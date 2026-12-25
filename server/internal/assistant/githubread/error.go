// Package githubread is how the hub reads GitHub: the authenticated gh executable, the diagnostics of a refusal with
// nothing private in them, and the errors a read ends in. It keeps no state and imports no sibling.
package githubread

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
)

// What a read of GitHub can end in; the callers test them with errors.Is.
var (
	ErrNotFound      = errors.New("not found")
	ErrUnprocessable = errors.New("unprocessable entity")
	ErrUnconfigured  = errors.New("GitHub authentication unavailable")
)

// ReadError is a refusal of GitHub: its status, a kind (rate_limit, permission, upstream, http) and the allowlisted detail.
type ReadError struct {
	Status int
	Kind   string
	Detail string
}

func (e *ReadError) Error() string {
	return fmt.Sprintf("GitHub answered %d (%s): %s", e.Status, e.Kind, e.Detail)
}

var diagnosticSecrets = lazyre.New(`(?i)(?:bearer\s+\S+|(?:github_pat_|gh[pousr]_)[a-z0-9_]+|https?://[^\s"<>]+|[a-z0-9._%+-]+@[a-z0-9.-]+\.[a-z]{2,})`)
var diagnosticAddresses = lazyre.New(`(?i)\b(?:(?:[0-9]{1,3}\.){3}[0-9]{1,3}|(?:[a-f0-9]{0,4}:){2,}[a-f0-9:]*)\b`)

// Diagnostic is s with secrets, addresses and links taken out and cut short.
func Diagnostic(s string) string {
	for _, name := range []string{"GH_TOKEN", "GITHUB_TOKEN"} {
		if token := strings.TrimSpace(os.Getenv(name)); token != "" {
			s = strings.ReplaceAll(s, token, "[redacted]")
		}
	}
	s = diagnosticSecrets.ReplaceAllString(s, "[redacted]")
	s = diagnosticAddresses.ReplaceAllStringFunc(s, func(value string) string {
		if net.ParseIP(value) != nil {
			return "[redacted]"
		}
		return value
	})
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > 512 {
		s = s[:512] + "..."
	}
	return s
}

// ResponseError is the ReadError of a response that is not a success.
func ResponseError(resp *http.Response) error {
	var body struct {
		Message string `json:"message"`
	}
	_ = json.NewDecoder(io.LimitReader(resp.Body, 16<<10)).Decode(&body)
	kind := "http"
	switch {
	case resp.StatusCode == 429 || resp.StatusCode == 403 && (resp.Header.Get("X-RateLimit-Remaining") == "0" || resp.Header.Get("Retry-After") != "" ||
		strings.Contains(strings.ToLower(body.Message), "rate limit")):
		kind = "rate_limit"
	case resp.StatusCode == 401 || resp.StatusCode == 403:
		kind = "permission"
	case resp.StatusCode >= 500:
		kind = "upstream"
	}
	fields := []string{"message=" + Diagnostic(body.Message)}
	for _, name := range []string{"X-RateLimit-Limit", "X-RateLimit-Remaining", "X-RateLimit-Used", "X-RateLimit-Reset", "X-RateLimit-Resource", "Retry-After", "X-GitHub-Request-Id"} {
		if value := resp.Header.Get(name); value != "" {
			fields = append(fields, name+"="+Diagnostic(value))
		}
	}
	return &ReadError{Status: resp.StatusCode, Kind: kind, Detail: strings.Join(fields, "; ")}
}
