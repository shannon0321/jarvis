package models

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/ai"
	"github.com/shannon0321/jarvis/server/internal/modelproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

const (
	anthropicRegionBlocked = `{"type":"error","error":{"type":"forbidden","message":"Request not allowed"}}`
	anthropicPermission    = `{"type":"error","error":{"type":"permission_error","message":"Your API key does not have permission to use the specified resource."}}`
	openAIStyleForbidden   = `{"error":{"message":"The API key doesn't have permission to access this model","type":"permission_denied_error"}}`
	plainForbidden         = `<html><body>403 Forbidden</body></html>`
)

func TestRegionBlockedBodies(t *testing.T) {
	untyped := `{"error":{"message":"Request not allowed."}}`
	for _, c := range []struct {
		body      string
		anthropic bool
		want      bool
	}{
		{anthropicRegionBlocked, true, true},
		{anthropicRegionBlocked, false, true}, // a relay passing Anthropic's block through
		{untyped, true, true},
		{untyped, false, false}, // a generic phrase from some other gateway
		{anthropicPermission, true, false},
		{openAIStyleForbidden, false, false},
		{plainForbidden, true, false},
		{`{"error":{"type":"permission_error","message":"Request not allowed"}}`, true, false},
	} {
		if got := regionBlocked([]byte(c.body), c.anthropic); got != c.want {
			t.Errorf("regionBlocked(%s, %v) = %v", c.body, c.anthropic, got)
		}
	}
}

// A non-Anthropic gateway answering 403 with the bare generic phrase keeps its own 403 text (#4482 review).
func TestResponsesProbeReadsStreamsLikeTheRuntime(t *testing.T) {
	delta := `data: {"type":"response.output_text.delta","delta":"hi"}`
	for name, c := range map[string]struct {
		body string
		ok   bool
	}{
		"completed over two data lines":    {delta + "\n\n" + "data: {\"type\":\n" + "data: \"response.completed\"}\n\n", true},
		"no blank line between events":     {delta + "\n" + `data: {"type":"response.completed"}` + "\n", true},
		"cut before the terminal event":    {delta + "\n\n", false},
		"failed without a blank line":      {delta + "\n" + `data: {"type":"response.failed"}` + "\n", false},
		"completed after failed, no blank": {delta + "\n" + `data: {"type":"response.failed"}` + "\n" + `data: {"type":"response.completed"}`, false},
		"completed after a comment and id": {": ping\n\n" + delta + "\n\nid: 2\n" + `data: {"type":"response.completed"}`, true},
	} {
		t.Run(name, func(t *testing.T) {
			drv, _ := modelproto.For(proto.ProtocolOpenAIResponses)
			if got := drv.VerifyProbeBody(strings.NewReader(c.body)); got != c.ok {
				t.Errorf("probe ok %v, want %v", got, c.ok)
			}
			gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = w.Write([]byte(c.body)) }))
			defer gw.Close()
			_, err := ai.New(ai.Config{API: "responses", BaseURL: gw.URL, APIKey: "k", Model: "m"}).Chat(context.Background(),
				ai.Request{Messages: []ai.Message{{Role: ai.RoleUser, Content: "a"}}})
			if (err == nil) != c.ok {
				t.Errorf("runtime err %v, want ok %v", err, c.ok)
			}
		})
	}
}

func TestChatProbeCompleted(t *testing.T) {
	// A response after the eight MiB budget must not count as a successful probe.
	overBudget := strings.Repeat(": ignored\n", (8<<20)/len(": ignored\n")+1) +
		`data: {"choices":[{"delta":{"content":"pong"},"finish_reason":"stop"}]}` + "\n\n"
	for _, tc := range []struct {
		name, body string
		want       bool
	}{
		{"not a stream", `{"error":"not a stream"}`, false},
		{"error event", `data: {"error":{"message":"failed"}}` + "\n\n", false},
		{"partial without finish", `data: {"choices":[{"delta":{"content":"partial"}}]}` + "\n\n", false},
		{"done only", `data: [DONE]` + "\n\n", false},
		{"stop without content", `data: {"choices":[{"finish_reason":"stop"}]}` + "\n\n", false},
		{"blank content", `data: {"choices":[{"delta":{"content":"  "}}]}` + "\n\ndata: [DONE]\n\n", false},
		{"other choice index", `data: {"choices":[{"index":1,"delta":{"content":"other"},"finish_reason":"stop"}]}` + "\n\ndata: [DONE]\n\n", false},
		{"content filter", `data: {"choices":[{"finish_reason":"content_filter"}]}` + "\n\n", false},
		{"refusal", `data: {"choices":[{"delta":{"refusal":"No"}}]}` + "\n\n", false},
		{"error after answer", `data: {"choices":[{"delta":{"content":"partial"},"finish_reason":"stop"}]}` + "\n\ndata: {\"error\":{\"message\":\"failed\"}}\n\n", false},
		{"invalid json", `data: {invalid}` + "\n\n", false},
		{"over budget", overBudget, false},
		{"content then done", `data: {"choices":[{"delta":{"content":"pong"}}]}` + "\n\ndata: [DONE]\n\n", true},
		{"finish length", `data: {"choices":[{"index":0,"delta":{"content":"pong"},"finish_reason":"length"}]}` + "\n\n", true},
		{"stop then usage", `data: {"choices":[{"index":0,"delta":{"content":"pong"},"finish_reason":"stop"}]}` + "\n\ndata: {\"choices\":[],\"usage\":{}}\n\n", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			drv, _ := modelproto.For(proto.ProtocolOpenAIChat)
			if got := drv.VerifyProbeBody(strings.NewReader(tc.body)); got != tc.want {
				t.Fatalf("chatProbeCompleted = %v, want %v", got, tc.want)
			}
		})
	}
}

// A stored Codex launcher's report is asked about Responses, whatever its stored api.
func TestCapabilityProtocol(t *testing.T) {
	for want, target := range map[string]probeTarget{
		"messages":         {},
		"responses":        {api: "responses"},
		"chat_completions": {api: "chat", kind: "api"},
	} {
		if got := target.capabilityProtocol(); got != want {
			t.Errorf("%+v: %s, want %s", target, got, want)
		}
	}
	if got := (probeTarget{agent: "codex"}).capabilityProtocol(); got != "responses" {
		t.Errorf("codex: %s", got)
	}
}
