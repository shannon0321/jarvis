package extmgr

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/connector"
)

func TestLarkCLIRecoveryPublicationRejectsRetiredInstances(t *testing.T) {
	for _, profile := range []string{"fixed", ""} {
		t.Run("profile_"+profile, func(t *testing.T) {
			baseStore := newBotStore()
			dir := t.TempDir()
			h := New(Options{Dir: dir, Config: &Config{Token: "synthetic-load-token", PublicURL: "http://hub.example", dir: dir}, Store: baseStore})
			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			close(h.started)
			log := recoveryCLI(t, h)
			h.cfg.Lark.CLI.Profile = profile
			options := json.RawMessage(`{"inbox_all_chats":["oc_saved"],"triage_rules":"Keep saved preferences"}`)
			cs := connectorSettings{Switch: map[string]bool{"larkcli": false}, Inbox: map[string]bool{"larkcli": false}, Options: map[string]json.RawMessage{"larkcli": options}}
			if err := baseStore.PutSetting(ctx, connectorSettingsKey, cs); err != nil {
				t.Fatal(err)
			}
			st := &dualLarkReadStore{Store: baseStore}
			st.failed.Store(true)
			h.store = st
			h.startConnectors(ctx)
			old := currentRecoveryCLI(h)
			if old == nil {
				t.Fatal("placeholder missing")
			}
			st.failed.Store(false)
			published, resume := make(chan struct{}), make(chan struct{})
			done := make(chan error, 1)
			go func() { done <- h.refreshLarkCLIConnectorAtPublication(ctx, func() { close(published); <-resume }) }()
			select {
			case <-published:
			case err := <-done:
				t.Fatalf("recovery skipped publication boundary: %v", err)
			}
			// This is the real concurrent caller, after Add exposed the new pointer and before its switch is applied.
			if st := connector.StatusOf(ctx, h.connectors.Get("larkcli")); st.State == connector.StateOK {
				t.Errorf("the disabled replacement was ok across the publication boundary: %+v", st)
			}
			if st := old.Status(ctx); st.State == connector.StateOK {
				t.Errorf("retired same-profile instance crossed publication: %+v", st)
			}
			raw, _ := os.ReadFile(log)
			if len(raw) > 0 {
				t.Errorf("publication quarantine executed CLI: %s", raw)
			}
			close(resume)
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if st := connector.StatusOf(ctx, h.connectors.Get("larkcli")); st.State != connector.StateDisabled {
				t.Errorf("durably disabled connector after publication: %+v", st)
			}
			if h.connectors.Enabled("larkcli") || h.connectors.Feeds("larkcli", connector.FeedInbox) {
				t.Fatal("publication changed durable off/feed policy")
			}
			if c := currentRecoveryCLI(h); c == nil || !strings.Contains(string(c.Options()), "oc_saved") {
				t.Fatal("publication lost durable options")
			}
			if err := h.setConnectorEnabled(ctx, "larkcli", true); err != nil {
				t.Fatal(err)
			}
			if st := connector.StatusOf(ctx, h.connectors.Get("larkcli")); st.State != connector.StateOK {
				t.Fatalf("normal enabled status: %+v", st)
			}
			if st := old.Status(ctx); st.State == connector.StateOK {
				t.Errorf("retired same-profile instance was ok after successful enable: %+v", st)
			}
		})
	}
}
