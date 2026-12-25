package extmgr

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/connector"
	"github.com/shannon0321/jarvis/server/internal/extwire"
)

func assertBotIdentities(t *testing.T, got, want []extwire.BotIdentity) {
	t.Helper()
	if !slices.Equal(got, want) {
		t.Fatalf("bot identities = %+v, want %+v", got, want)
	}
}

func latestBotIdentities(t *testing.T, h *Manager) []extwire.BotIdentity {
	t.Helper()
	hub := hubOf(h)
	hub.mu.Lock()
	defer hub.mu.Unlock()
	if len(hub.reports) == 0 {
		t.Fatal("no extension report sent")
	}
	return hub.reports[len(hub.reports)-1].BotIdentities
}

type identityWeChatConnector struct{}

func (*identityWeChatConnector) ID() string   { return "wechat" }
func (*identityWeChatConnector) Name() string { return "WeChat" }
func (*identityWeChatConnector) Manifest() connector.Manifest {
	return connector.Manifest{Capabilities: []connector.Capability{connector.CapStatus}}
}
func (*identityWeChatConnector) Status(context.Context) connector.Status {
	return connector.Status{State: connector.StateOK, Account: "WeChat 123456"}
}

func TestWeChatBotIdentityReport(t *testing.T) {
	h := newTestManager(t)
	h.store = newKeepStore()
	h.connectors = h.newConnectors(nil)
	if err := h.addConnector(&identityWeChatConnector{}); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	sec := h.secretsFor("wechat")
	save := func(raw string) {
		t.Helper()
		if err := sec.Save(ctx, []byte(raw)); err != nil {
			t.Fatal(err)
		}
	}
	assertBotIdentities(t, h.report().BotIdentities, nil)
	save(`{"creds":{"user_id":"example-user-123456","bot_id":"example-bot","token":"example-token"},"context":"context-token"}`)
	want := []extwire.BotIdentity{{Kind: "wechat", ID: "example-user-123456"}}
	assertBotIdentities(t, latestBotIdentities(t, h), want)
	hub := hubOf(h)
	hub.mu.Lock()
	reports := len(hub.reports)
	hub.mu.Unlock()
	save(`{"creds":{"user_id":"example-user-123456","token":"rotated-token"},"cursor":"next","context":"next-context"}`)
	hub.mu.Lock()
	unchanged := len(hub.reports) == reports
	hub.mu.Unlock()
	if !unchanged {
		t.Fatal("cursor, context and token changes must not resend an unchanged bot identity")
	}
	raw, err := json.Marshal(h.report())
	if err != nil || strings.Contains(string(raw), "example-token") || strings.Contains(string(raw), "context-token") || strings.Contains(string(raw), "example-bot") {
		t.Fatalf("report leaked more than the bound account identity: %s, %v", raw, err)
	}
	if err := h.setConnectorEnabled(ctx, "wechat", false); err != nil {
		t.Fatal(err)
	}
	assertBotIdentities(t, latestBotIdentities(t, h), nil)
	if err := h.setConnectorEnabled(ctx, "wechat", true); err != nil {
		t.Fatal(err)
	}
	assertBotIdentities(t, latestBotIdentities(t, h), want)
	// Another account with the same displayed suffix must still be a different identity.
	save(`{"creds":{"user_id":"other-user-123456","token":"new-token"}}`)
	assertBotIdentities(t, latestBotIdentities(t, h), []extwire.BotIdentity{{Kind: "wechat", ID: "other-user-123456"}})
	// Unbinding keeps old tokens for iLink, but must immediately remove the reported identity.
	save(`{"old":["example-token","new-token"]}`)
	assertBotIdentities(t, latestBotIdentities(t, h), nil)
	save(`{"creds":{"user_id":"example-user-123456"}}`)
	assertBotIdentities(t, latestBotIdentities(t, h), want)
	if err := sec.Delete(ctx); err != nil {
		t.Fatal(err)
	}
	assertBotIdentities(t, latestBotIdentities(t, h), nil)
	save(`{"creds":{}}`)
	assertBotIdentities(t, latestBotIdentities(t, h), nil)
	save(`invalid state`)
	assertBotIdentities(t, latestBotIdentities(t, h), nil)
}
