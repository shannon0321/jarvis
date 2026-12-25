package models

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// storedProbe answers a stored launcher's probe target from what the settings keep, with its old key.
type storedProbe struct{ d *Domain }

func (p storedProbe) StoredProvider(ctx context.Context, name string) (ProbeProvider, error) {
	list, err := p.d.ReadStoredLaunchers(ctx)
	if err != nil {
		return ProbeProvider{}, err
	}
	i := slices.IndexFunc(list, func(l StoredLauncher) bool { return l.Name == name })
	if i < 0 {
		return ProbeProvider{}, http.ErrMissingFile
	}
	return ProbeProvider{Launcher: list[i].ManagedLauncher, Key: "old-secret"}, nil
}

func (storedProbe) NodeTransport(string) http.RoundTripper { return nil }

func TestManageLaunchersGuardsTheMainConversationsLauncher(t *testing.T) {
	t.Parallel()
	var accepted atomic.Value // the key the gateway takes
	accepted.Store("accepted-secret")
	gw := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if key := accepted.Load().(string); r.Header.Get("x-api-key") != key && r.Header.Get("Authorization") != "Bearer "+key {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"}}`))
			return
		}
		_, _ = w.Write([]byte(`{"content":[{"type":"text","text":"ok"}]}`))
	}))
	defer gw.Close()
	d, ctrl, approveCalls, read := testLauncherSettingsHarness(t, "box")
	d.probe, d.probeTimeout = storedProbe{d}, 5*time.Second
	main := "gateway"
	ctrl.Main = func(context.Context) string { return main }
	ctrl.Delete = func(ctx context.Context, name, _ string) (bool, int, error) {
		list := slices.DeleteFunc(read(), func(l StoredLauncher) bool { return l.Name == name })
		return true, http.StatusOK, d.store().PutSetting(ctx, ManagedLaunchersKey, list)
	}
	call := func(raw string) proto.ToolResult {
		t.Helper()
		return d.ManageLaunchers(t.Context(), assistantwire.ToolCall{Name: "persona_settings", SessionID: "main", MachineID: "box"}, json.RawMessage(raw), ctrl, i18n.Default)
	}
	if res := call(`{"key":"launchers","action":"add","value":{"name":"gateway","base_url":"` + gw.URL + `","model":"m1","key_mode":"placeholder"}}`); res.IsError {
		t.Fatalf("add: %s", toolResultText(res))
	}
	sealed := read()[0].KeySealed

	// Removing what the main conversation runs on would leave it nothing: refused before any card.
	calls := *approveCalls
	if res := call(`{"key":"launchers","action":"remove","id":"gateway"}`); !res.IsError || toolResultText(res) != "main_launcher_in_use" || *approveCalls != calls {
		t.Fatalf("remove of the main launcher: %s (cards %d → %d)", toolResultText(res), calls, *approveCalls)
	}

	// A new key the gateway refuses is checked once approved and not saved.
	res := call(`{"key":"launchers","action":"set","value":{"name":"gateway","key_mode":"owner"}}`)
	if res.IsError || !strings.Contains(toolResultText(res), `"refused":"main_launcher_check_failed"`) || !strings.Contains(toolResultText(res), `"saved":false`) ||
		strings.Contains(toolResultText(res), "example-secret") {
		t.Fatalf("refused key: %s", toolResultText(res))
	}
	if got := read()[0].KeySealed; got != sealed {
		t.Fatalf("a refused key was saved: %q → %q", sealed, got)
	}
	// One it takes is saved.
	accepted.Store("example-secret")
	if res := call(`{"key":"launchers","action":"set","value":{"name":"gateway","key_mode":"owner"}}`); res.IsError || strings.Contains(toolResultText(res), "refused") {
		t.Fatalf("accepted key: %s", toolResultText(res))
	}
	if got := read()[0].KeySealed; got != "sealed:example-secret" {
		t.Fatalf("accepted key not saved: %q", got)
	}

	// Once the main conversation runs on another launcher, the old one can go.
	main = "claude"
	if res := call(`{"key":"launchers","action":"remove","id":"gateway"}`); res.IsError || len(read()) != 0 {
		t.Fatalf("remove of another launcher: %s %+v", toolResultText(res), read())
	}
}
