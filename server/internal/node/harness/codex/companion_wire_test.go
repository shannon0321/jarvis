package codex

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

func TestScanMessagesSkipsBlankLinesAndStartupBannersWhileReportingMidStreamCorruption(t *testing.T) {
	t.Parallel()
	stream := strings.Join([]string{
		"",
		"   \r",
		"Loading login shell profile...\r",
		"\x1b[32m[env] ready\x1b[0m",
		"",
		`{"id":1,"result":{"ok":true}}`,
		"   ",
		"\r",
		`{"method":"account/updated"}`,
		"unexpected plain text mid-stream",
		`{malformed`,
		`{"id":"req-1","method":"item/commandExecution/requestApproval","params":{"itemId":"cmd"}}`,
		"",
		"  \t\r",
	}, "\n") + "\n"

	var received []Message
	malformed := 0
	err := scanMessages(strings.NewReader(stream), 1<<20, func(m Message) {
		received = append(received, m)
	}, func() {
		malformed++
	})
	if err != nil {
		t.Fatalf("scanMessages returned error: %v", err)
	}
	if len(received) != 3 {
		t.Fatalf("received %d messages, want 3: %+v", len(received), received)
	}
	if malformed != 2 {
		t.Fatalf("malformed = %d, want 2 (only mid-stream non-JSON and broken JSON)", malformed)
	}
}

func TestCompanionHandlesMcpServerElicitationRequests(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()

	native, app := newAppFixture(t)
	r := NewRuntime(Config{
		Dialect:           "codex",
		Clock:             clockFixture{},
		PersonaExecutable: "/fixture/personad",
		TicketIssuer:      ticketFixture{},
		Profiles: []Profile{{
			Name: "codex", Model: "fixture", Shell: "bash", Command: "codex",
		}},
		OnUnhandledEvent: func(e UnhandledEvent) {
			t.Errorf("unexpected unhandled event: %+v", e)
		},
		Spawner: spawnFixture(func(context.Context, Launch) (io.ReadWriteCloser, error) {
			return native, nil
		}),
	})

	runtimeSide, nodeSide := net.Pipe()
	defer runtimeSide.Close()
	defer nodeSide.Close()

	asked := make(chan proto.Interaction, 4)
	answers := make(chan proto.Resolution, 4)
	hello := make(chan struct{})
	node := rpc.New("node", nodeSide)
	node.OnRequest = func(ctx context.Context, method string, raw json.RawMessage) (any, error) {
		switch method {
		case "runtime.hello":
			close(hello)
			return map[string]bool{"ok": true}, nil
		case "interaction.create":
			var p struct{ Interaction proto.Interaction }
			if err := json.Unmarshal(raw, &p); err != nil {
				return nil, err
			}
			asked <- p.Interaction
			select {
			case res := <-answers:
				return res, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		default:
			return nil, errors.New("unexpected request: " + method)
		}
	}
	go func() { _ = node.Serve(ctx, nodeSide) }()
	go func() { _ = r.Serve(ctx, runtimeSide) }()

	ready := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		app.answer(app.receive("initialize"), map[string]any{})
		app.receive("initialized")
		start := app.receive("thread/start")
		app.event("thread/started", map[string]any{"thread": map[string]string{"id": "thread-main"}})
		app.answer(start, map[string]any{"thread": map[string]string{"id": "thread-main"}, "model": "fixture"})
		close(ready)

		app.write(map[string]any{
			"id":     "elicit-form",
			"method": "mcpServer/elicitation/request",
			"params": map[string]any{
				"threadId":      "thread-main",
				"turnId":        nil,
				"serverName":    "example-mcp",
				"environmentId": nil,
				"mode":          "form",
				"_meta":         nil,
				"message":       "Select target environment",
				"requestedSchema": map[string]any{
					"type": "object",
					"properties": map[string]any{
						"env": map[string]any{
							"type":  "string",
							"title": "Environment",
							"oneOf": []map[string]string{
								{"const": "staging", "title": "Staging"},
								{"const": "prod", "title": "Production"},
							},
						},
						"tags": map[string]any{
							"type": "array",
							"items": map[string]any{
								"anyOf": []map[string]string{
									{"const": "fast", "title": "Fast"},
									{"const": "safe", "title": "Safe"},
								},
							},
						},
					},
					"required": []string{"env"},
				},
			},
		})
		formReply := app.receive("")
		if formReply.Error != nil || !strings.Contains(string(formReply.Result), `"action":"accept"`) ||
			!strings.Contains(string(formReply.Result), `"env":"staging"`) {
			t.Errorf("form elicitation reply = result:%s err:%+v", formReply.Result, formReply.Error)
		}

		app.write(map[string]any{
			"id":     "elicit-url",
			"method": "mcpServer/elicitation/request",
			"params": map[string]any{
				"threadId":      "thread-main",
				"turnId":        "turn-1",
				"serverName":    "example-mcp",
				"mode":          "url",
				"message":       "Authorize in browser",
				"url":           "https://example.com/oauth/authorize",
				"elicitationId": "req-oauth-1",
			},
		})
		urlReply := app.receive("")
		if urlReply.Error != nil || !strings.Contains(string(urlReply.Result), `"action":"decline"`) {
			t.Errorf("dismissed url elicitation reply = result:%s err:%+v", urlReply.Result, urlReply.Error)
		}

		app.write(map[string]any{
			"id":     "elicit-openai-form",
			"method": "mcpServer/elicitation/request",
			"params": map[string]any{
				"threadId":        "thread-main",
				"serverName":      "example-mcp",
				"mode":            "openai/form",
				"message":         "Proprietary form",
				"requestedSchema": map[string]any{"custom": true},
			},
		})
		proprietaryReply := app.receive("")
		if proprietaryReply.Error != nil || !strings.Contains(string(proprietaryReply.Result), `"action":"decline"`) {
			t.Errorf("openai/form elicitation reply = result:%s err:%+v", proprietaryReply.Result, proprietaryReply.Error)
		}
	}()

	select {
	case <-hello:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	var started struct{ Session proto.Session }
	callFixture(t, ctx, node, "session.start", map[string]string{"launcher": "codex"}, &started)
	<-ready

	answers <- proto.Resolution{Action: "accept", Content: map[string]any{"env": "staging", "tags": []string{"safe"}}}
	var ixForm proto.Interaction
	select {
	case ixForm = <-asked:
	case <-done:
		t.Fatal("app-server stream finished before form elicitation created an interaction card")
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if ixForm.Kind != proto.IxElicitation || ixForm.MCPServerName != "example-mcp" || ixForm.Elicitation == nil ||
		ixForm.Elicitation.Mode != "form" || !strings.Contains(string(ixForm.Elicitation.RequestedSchema), `"enum":["staging","prod"]`) ||
		!strings.Contains(string(ixForm.Elicitation.RequestedSchema), `"enumNames":["Staging","Production"]`) {
		t.Fatalf("form interaction = %+v schema=%s", ixForm, ixForm.Elicitation.RequestedSchema)
	}

	answers <- proto.Resolution{Dismiss: true}
	var ixURL proto.Interaction
	select {
	case ixURL = <-asked:
	case <-done:
		t.Fatal("app-server stream finished before url elicitation created an interaction card")
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if ixURL.Kind != proto.IxElicitation || ixURL.Elicitation == nil || ixURL.Elicitation.Mode != "url" ||
		ixURL.Elicitation.URL != "https://example.com/oauth/authorize" || ixURL.Elicitation.ID != "req-oauth-1" {
		t.Fatalf("url interaction = %+v", ixURL)
	}

	select {
	case <-done:
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func TestCompanionDistinguishesInteractiveAndPassiveUnhandledNoticeSeverity(t *testing.T) {
	t.Parallel()
	var recorded []UnhandledEvent
	r := NewRuntime(Config{Dialect: "codex", Clock: clockFixture{}, OnUnhandledEvent: func(e UnhandledEvent) {
		recorded = append(recorded, e)
	}})
	var replies []Message
	s := r.newSession(Profile{Name: "codex"}, t.TempDir())
	s.row.SourceThreadID = "thread-1"
	p := &companion{
		r: r, primary: s, threads: map[string]*companionSession{"thread-1": s},
		wire: BindWire(func(raw []byte) error {
			var m Message
			_ = json.Unmarshal(raw, &m)
			replies = append(replies, m)
			return nil
		}, make(chan struct{}), func(Message) {}),
	}

	p.event(Message{Method: "future/passiveNotification", Params: json.RawMessage(`{"threadId":"thread-1"}`)})
	p.event(Message{ID: json.RawMessage(`99`), Method: "future/requestApproval", Params: json.RawMessage(`{"threadId":"thread-1"}`)})

	if len(recorded) != 2 || len(s.items) != 2 || len(replies) != 1 || replies[0].Error == nil {
		t.Fatalf("recorded=%d items=%d replies=%d", len(recorded), len(s.items), len(replies))
	}
	if got := s.items[0].Facets.Notice.Severity; got != proto.NoticeSeverityInfo {
		t.Fatalf("passive notification severity = %q, want %q", got, proto.NoticeSeverityInfo)
	}
	if got := s.items[1].Facets.Notice.Severity; got != proto.NoticeSeverityWarning {
		t.Fatalf("interactive server request severity = %q, want %q", got, proto.NoticeSeverityWarning)
	}
}
