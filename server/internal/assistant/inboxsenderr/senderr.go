// Package inboxsenderr formats coded Inbox reply send failures for HTTP clients
// without leaking source CLI details into responses or logs.
package inboxsenderr

import (
	"net/http"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

type failureSpec struct {
	status    int
	retryable bool
	key       string
}

var failures = map[string]failureSpec{
	assistantwire.CodeInboxCannotReply:       {http.StatusConflict, false, "inbox-errors.send_cannot_reply"},
	assistantwire.CodeInboxSourceUnavailable: {http.StatusServiceUnavailable, false, "inbox-errors.send_source_unavailable"},
	assistantwire.CodeInboxSourceSignedOut:   {http.StatusServiceUnavailable, false, "inbox-errors.send_signed_out"},
	assistantwire.CodeInboxSendDenied:        {http.StatusBadGateway, false, "inbox-errors.send_denied"},
	assistantwire.CodeInboxSendRateLimited:   {http.StatusTooManyRequests, true, "inbox-errors.send_rate_limited"},
	assistantwire.CodeInboxSendFailed:        {http.StatusBadGateway, true, "inbox-errors.send_failed"},
	assistantwire.CodeInboxSendUnrecorded:    {http.StatusServiceUnavailable, true, "inbox-errors.send_unrecorded"},
}
