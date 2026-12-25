package a2aclient

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/a2awire"
)

// The errors a caller branches on. None of them is worth retrying: they describe the request or the agent, not the
// network.
var (
	// ErrOriginMismatch: a credential was asked to authenticate a request to an origin it is not bound to. Nothing
	// was attached and nothing was sent.
	ErrOriginMismatch = errors.New("a2aclient: the request's origin is not the credential's origin")
	// ErrRedirect: the agent answered an RPC with a redirect. RPCs never follow one, whatever the HTTP client does.
	ErrRedirect = errors.New("a2aclient: the agent answered with a redirect, which is never followed")
	// ErrResponseTooLarge: a response body, a token response or one stream event passed its bound.
	ErrResponseTooLarge = errors.New("a2aclient: response too large")
	// ErrInvalidResponse: the agent's answer is not what the protocol says it is.
	ErrInvalidResponse = errors.New("a2aclient: invalid agent response")
	// ErrUnsupportedBinding: the interface's protocolBinding is neither JSONRPC nor HTTP+JSON.
	ErrUnsupportedBinding = errors.New("a2aclient: unsupported protocol binding")
	// ErrInsecureTokenURL: an OAuth 2.0 token URL is not https.
	ErrInsecureTokenURL = errors.New("a2aclient: the token URL is not https")
)

// RPCError is an error the agent answered: a JSON-RPC error object (Code from the response, HTTPStatus that of
// the HTTP response carrying it, usually 200), or a non-2xx HTTP status (HTTPStatus set; Code mapped from the
// body through the A2A error table where it names an A2A error, else 0).
type RPCError struct {
	Code       int
	Message    string
	HTTPStatus int
}

func (e *RPCError) Error() string {
	if e.Code != 0 {
		return fmt.Sprintf("a2aclient: agent error %d (HTTP %d): %s", e.Code, e.HTTPStatus, e.Message)
	}
	return fmt.Sprintf("a2aclient: agent answered HTTP %d: %s", e.HTTPStatus, e.Message)
}

// TokenError is an OAuth 2.0 token endpoint's refusal (RFC 6749 §5.2): its HTTP status and its error code.
type TokenError struct {
	HTTPStatus int
	Code       string
}

func (e *TokenError) Error() string {
	if e.Code != "" {
		return fmt.Sprintf("a2aclient: token endpoint answered HTTP %d (%s)", e.HTTPStatus, e.Code)
	}
	return fmt.Sprintf("a2aclient: token endpoint answered HTTP %d", e.HTTPStatus)
}

// IsNotCancelable reports whether err is the agent's TaskNotCancelableError (-32002).
func IsNotCancelable(err error) bool { return rpcCode(err) == a2awire.CodeTaskNotCancelable }

func rpcCode(err error) int {
	var e *RPCError
	if errors.As(err, &e) {
		return e.Code
	}
	return 0
}

// Retryable reports whether the same request may succeed later: a network failure or timeout, or an HTTP 408,
// 425, 429 or 5xx (from the agent or the token endpoint). A JSON-RPC error, a policy refusal, a certificate
// failure, the caller's cancellation and this package's own sentinels are not retryable.
func Retryable(err error) bool {
	if err == nil {
		return false
	}
	var re *RPCError
	if errors.As(err, &re) {
		return retryableStatus(re.HTTPStatus)
	}
	var te *TokenError
	if errors.As(err, &te) {
		return retryableStatus(te.HTTPStatus)
	}
	for _, s := range []error{ErrOriginMismatch, ErrRedirect, ErrResponseTooLarge, ErrInvalidResponse,
		ErrUnsupportedBinding, ErrInsecureTokenURL, context.Canceled} {
		if errors.Is(err, s) {
			return false
		}
	}
	var (
		certErr     *tls.CertificateVerificationError
		authErr     x509.UnknownAuthorityError
		hostErr     x509.HostnameError
		invalidCert x509.CertificateInvalidError
	)
	if errors.As(err, &certErr) || errors.As(err, &authErr) || errors.As(err, &hostErr) || errors.As(err, &invalidCert) {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
		return true
	}
	var dnsErr *net.DNSError
	if errors.As(err, &dnsErr) {
		return dnsErr.IsTimeout || dnsErr.IsTemporary
	}
	var netErr net.Error
	if errors.As(err, &netErr) && netErr.Timeout() {
		return true
	}
	var opErr *net.OpError
	return errors.As(err, &opErr)
}

func retryableStatus(code int) bool {
	return code == http.StatusRequestTimeout || code == http.StatusTooEarly || code == http.StatusTooManyRequests ||
		code >= 500 && code <= 599
}

// NextPoll is how long to wait before the next GetTask poll, attempt counting the polls already made from 0:
// 2 s, 4 s, 8 s, … doubling up to 5 minutes. It is deterministic: callers add no jitter they cannot test.
func NextPoll(attempt int) time.Duration {
	const (
		first = 2 * time.Second
		limit = 5 * time.Minute
	)
	if attempt <= 0 {
		return first
	}
	if attempt >= 8 { // 2 s << 8 already passes the limit
		return limit
	}
	return min(first<<attempt, limit)
}

// statusError turns a non-2xx response into an *RPCError: a JSON-RPC error object in the body, or an HTTP+JSON
// google.rpc.Status whose ErrorInfo reason names an A2A error (§11.6), or the bare status. A 404 on a task's own
// operation without a reason is the task's absence (§5.4).
func statusError(resp *http.Response, taskScoped bool) error {
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
	e := &RPCError{HTTPStatus: resp.StatusCode, Message: http.StatusText(resp.StatusCode)}
	var rpc a2awire.JSONRPCResponse
	if json.Unmarshal(raw, &rpc) == nil && rpc.JSONRPC == a2awire.JSONRPCVersion && rpc.Error != nil {
		e.Code, e.Message = rpc.Error.Code, clipText(rpc.Error.Message)
		return e
	}
	if code, msg, ok := parseStatusBody(raw); ok {
		e.Code = code
		if msg != "" {
			e.Message = msg
		}
	}
	if e.Code == 0 && taskScoped && resp.StatusCode == http.StatusNotFound {
		e.Code = a2awire.CodeTaskNotFound
	}
	return e
}

// parseStatusBody reads an HTTP+JSON error body {"error":{code,status,message,details:[ErrorInfo]}}: the A2A code
// its ErrorInfo reason names (or a JSON-RPC code an agent put in error.code), and its message.
func parseStatusBody(raw []byte) (code int, msg string, ok bool) {
	var body struct {
		Error *struct {
			Code    json.RawMessage `json:"code"`
			Message string          `json:"message"`
			Details []struct {
				Type   string `json:"@type"`
				Reason string `json:"reason"`
			} `json:"details"`
		} `json:"error"`
	}
	if json.Unmarshal(raw, &body) != nil || body.Error == nil {
		return 0, "", false
	}
	for _, d := range body.Error.Details {
		if !strings.HasSuffix(d.Type, "google.rpc.ErrorInfo") {
			continue
		}
		if c := reasonCode(d.Reason); c != 0 {
			code = c
			break
		}
	}
	if code == 0 {
		var n int
		if json.Unmarshal(body.Error.Code, &n) == nil && (n <= -32000 && n >= -32099 || n <= -32600 && n >= -32700) {
			code = n
		}
	}
	return code, clipText(body.Error.Message), true
}

// reasonCode maps an ErrorInfo reason (the A2A error's name in UPPER_SNAKE_CASE without "Error") to its code.
func reasonCode(reason string) int {
	switch strings.ToUpper(strings.TrimSpace(reason)) {
	case "TASK_NOT_FOUND":
		return a2awire.CodeTaskNotFound
	case "TASK_NOT_CANCELABLE":
		return a2awire.CodeTaskNotCancelable
	case "PUSH_NOTIFICATION_NOT_SUPPORTED":
		return a2awire.CodePushNotificationNotSupported
	case "UNSUPPORTED_OPERATION":
		return a2awire.CodeUnsupportedOperation
	case "CONTENT_TYPE_NOT_SUPPORTED":
		return a2awire.CodeContentTypeNotSupported
	case "INVALID_AGENT_RESPONSE":
		return a2awire.CodeInvalidAgentResponse
	case "EXTENDED_AGENT_CARD_NOT_CONFIGURED":
		return a2awire.CodeExtendedAgentCardNotConfigured
	case "EXTENSION_SUPPORT_REQUIRED":
		return a2awire.CodeExtensionSupportRequired
	case "VERSION_NOT_SUPPORTED":
		return a2awire.CodeVersionNotSupported
	}
	return 0
}

// clipText keeps an agent-supplied message printable and short: control and format runes go, and it stops at
// maxMessage bytes on a rune boundary.
func clipText(s string) string {
	var b strings.Builder
	for _, r := range s {
		if r == utf8.RuneError || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			continue
		}
		if b.Len()+utf8.RuneLen(r) > maxMessage {
			break
		}
		b.WriteRune(r)
	}
	return b.String()
}
