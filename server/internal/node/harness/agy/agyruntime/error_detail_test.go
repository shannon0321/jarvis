package agyruntime

import (
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestFailureNoticesAreClassifiedByTheirEvidence(t *testing.T) {
	cases := []struct {
		name, notice, kind string
	}{
		{"exhausted quota", "agent executor error: transport error (ResourceExhausted, HTTP 429): RESOURCE_EXHAUSTED: Individual quota reached for this model.", proto.TurnErrorUsageLimit},
		{"burst rate limit", "agent executor error: transport error (ResourceExhausted, HTTP 429): RESOURCE_EXHAUSTED: too many requests, rate limit exceeded", proto.TurnErrorTransient},
		{"outage", "agent executor error: transport error (Unavailable, HTTP 503): service unavailable", proto.TurnErrorTransient},
		{"no evidence", "agent executor error: something odd happened", proto.TurnErrorTransient},
		{"inline media budget", "agent executor error: mediaresolve: request inline media budget exceeded (25165824)", proto.TurnErrorUser},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := classifyTurnFailure(firstDiagnosticLine(c.notice), sanitizeDiagnosticLines(c.notice))
			if f.Kind != c.kind || f.Code == "" || f.Message == "" {
				t.Fatalf("classified %q as %+v, want kind %s", c.notice, f, c.kind)
			}
		})
	}
}

func TestFailureNoticesHideCredentialsAndLinks(t *testing.T) {
	notice := "agent executor error: request failed: api_key=fixture-secret-value see https://example.invalid/help?token=x"
	f := classifyTurnFailure(firstDiagnosticLine(notice), sanitizeDiagnosticLines(notice))
	if strings.Contains(f.Message, "fixture-secret-value") || strings.Contains(f.Message, "example.invalid") {
		t.Fatalf("failure message kept a credential or link: %q", f.Message)
	}
}

func TestAnEmptyNoticeStillFailsTheTurn(t *testing.T) {
	f := classifyTurnFailure("", "")
	if f.Code != "agy_turn_failed" || f.Kind != proto.TurnErrorTransient || f.Message == "" {
		t.Fatalf("empty notice = %+v", f)
	}
}

func TestAnInlineMediaBudgetFailureIsAnImageLimitAContinueCannotFix(t *testing.T) {
	notice := "agent executor error: transport error (InvalidArgument, HTTP 400)\nmediaresolve: request inline media budget exceeded (25165824)"
	f := classifyTurnFailure(firstDiagnosticLine(notice), sanitizeDiagnosticLines(notice))
	if f.Code != proto.TurnErrorImagesTooLarge || f.Kind == proto.TurnErrorTransient {
		t.Fatalf("inline media budget failure = %+v", f)
	}
	if !isHeldCLIWarningFailure("⚠ mediaresolve: request inline media budget exceeded (25165824)") {
		t.Fatal("a held media budget notice was not taken for a failure")
	}
}
