package a2aclient

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/a2awire"
)

func TestNextPollDoublesFromTwoSecondsUpToFiveMinutes(t *testing.T) {
	t.Parallel()
	for attempt, want := range map[int]time.Duration{
		-1: 2 * time.Second, 0: 2 * time.Second, 1: 4 * time.Second, 2: 8 * time.Second, 3: 16 * time.Second,
		6: 128 * time.Second, 7: 256 * time.Second, 8: 5 * time.Minute, 9: 5 * time.Minute, 1 << 20: 5 * time.Minute,
	} {
		if got := NextPoll(attempt); got != want {
			t.Errorf("NextPoll(%d) = %v, want %v", attempt, got, want)
		}
	}
}

func TestRetryableSeparatesTransientFailures(t *testing.T) {
	t.Parallel()
	refused := &url.Error{Op: "Post", URL: "https://agent.example.com", Err: &net.OpError{Op: "dial", Net: "tcp",
		Err: syscall.ECONNREFUSED}}
	for err, want := range map[error]bool{
		nil:                                                  false,
		&RPCError{HTTPStatus: 408}:                           true,
		&RPCError{HTTPStatus: 425}:                           true,
		&RPCError{HTTPStatus: 429}:                           true,
		&RPCError{HTTPStatus: 500}:                           true,
		&RPCError{HTTPStatus: 503}:                           true,
		&RPCError{HTTPStatus: 400}:                           false,
		&RPCError{HTTPStatus: 401}:                           false,
		&RPCError{HTTPStatus: 404, Code: -32001}:             false,
		&RPCError{HTTPStatus: 200, Code: -32603}:             false, // a JSON-RPC error: the agent answered
		&TokenError{HTTPStatus: 502}:                         true,
		&TokenError{HTTPStatus: 400}:                         false,
		fmt.Errorf("wrapped: %w", refused):                   true,
		io.ErrUnexpectedEOF:                                  true,
		context.DeadlineExceeded:                             true,
		context.Canceled:                                     false,
		ErrRedirect:                                          false,
		ErrOriginMismatch:                                    false,
		ErrResponseTooLarge:                                  false,
		ErrInvalidResponse:                                   false,
		errors.New("refused by egress policy"):               false,
		&net.DNSError{Err: "no such host", IsNotFound: true}: false,
		&net.DNSError{Err: "timeout", IsTimeout: true}:       true,
	} {
		if got := Retryable(err); got != want {
			t.Errorf("Retryable(%v) = %v, want %v", err, got, want)
		}
	}
}

func TestErrorBodiesMapToA2ACodes(t *testing.T) {
	t.Parallel()
	errorInfo := func(status int, reason string) string {
		return fmt.Sprintf(`{"error":{"code":%d,"message":"m","details":[{"@type":`+
			`"type.googleapis.com/google.rpc.ErrorInfo","reason":%q,"domain":"a2a-protocol.org"}]}}`, status, reason)
	}
	tests := []struct {
		name       string
		status     int
		body       string
		taskScoped bool
		want       int
	}{
		{"task not found", 404, errorInfo(404, "TASK_NOT_FOUND"), false, a2awire.CodeTaskNotFound},
		{"not cancelable", 400, errorInfo(400, "TASK_NOT_CANCELABLE"), true, a2awire.CodeTaskNotCancelable},
		{"unsupported operation", 400, errorInfo(400, "UNSUPPORTED_OPERATION"), false, a2awire.CodeUnsupportedOperation},
		{"version not supported", 400, errorInfo(400, "VERSION_NOT_SUPPORTED"), false, a2awire.CodeVersionNotSupported},
		{"card not configured", 400, errorInfo(400, "EXTENDED_AGENT_CARD_NOT_CONFIGURED"), false,
			a2awire.CodeExtendedAgentCardNotConfigured},
		{"bare 404 on a task", 404, ``, true, a2awire.CodeTaskNotFound},
		{"bare 404 elsewhere", 404, `not found`, false, 0},
		{"JSON-RPC code in the status", 400, `{"error":{"code":-32002,"message":"m"}}`, false, a2awire.CodeTaskNotCancelable},
		{"JSON-RPC error body", 500, `{"jsonrpc":"2.0","id":null,"error":{"code":-32603,"message":"m"}}`, false, -32603},
		{"unknown reason", 400, errorInfo(400, "SOMETHING_NEW"), false, 0},
	}
	for _, tt := range tests {
		resp := &http.Response{StatusCode: tt.status, Body: io.NopCloser(strings.NewReader(tt.body))}
		err := statusError(resp, tt.taskScoped)
		var rpcErr *RPCError
		if !errors.As(err, &rpcErr) || rpcErr.Code != tt.want || rpcErr.HTTPStatus != tt.status {
			t.Errorf("%s: err = %#v, want code %d with HTTP %d", tt.name, err, tt.want, tt.status)
		}
	}
}

func TestAgentMessagesAreClipped(t *testing.T) {
	t.Parallel()
	got := clipText("bad\x1b[31m‮word" + strings.Repeat("é", 400))
	if strings.ContainsAny(got, "\x1b‮") || len(got) > maxMessage || !strings.HasPrefix(got, "bad[31mword") {
		t.Fatalf("clipText = %q (%d bytes)", got, len(got))
	}
}

// IsTaskNotFound reports whether err is the agent's TaskNotFoundError (-32001, or HTTP 404 on a task).
func IsTaskNotFound(err error) bool { return rpcCode(err) == a2awire.CodeTaskNotFound }
