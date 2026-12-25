package extmgr

import (
	"encoding/json"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/extension"
)

// A hub that saved a setting this build no longer has (screen_x264) still takes the machine page's switches, and the
// old value leaves with the first save. A key that was never saved is refused as before.
func TestARetiredSettingLeavesWithTheNextSave(t *testing.T) {
	h, store := newTestManager(t), newExtensionStore()
	h.store = store
	if err := store.PutExtension(t.Context(), extension.Record{
		ID: cuaExtensionID, Source: extension.SourceBuiltin, Enabled: true,
		Config: json.RawMessage(`{"screen_x264": ["mac"]}`),
	}); err != nil {
		t.Fatal(err)
	}
	startTestExtensions(t, h)
	mux := h.routes()
	computerMac(t, h, "mac")
	if code, out := call(t, mux, "PUT", "/api/v1/machines/mac/computer", h.cfg.Token, `{"enabled": true}`); code != 200 || out["enabled"] != true {
		t.Fatalf("turned on: %d %v", code, out)
	}
	var saved map[string]any
	_ = json.Unmarshal(h.extensions.reg.SavedConfig(h.extensions.reg.Get(cuaExtensionID)), &saved)
	if _, left := saved["screen_x264"]; left || saved["machines"] == nil {
		t.Fatalf("saved = %v", saved)
	}
	if err := h.extensions.reg.SetConfig(t.Context(), cuaExtensionID, json.RawMessage(`{"never_a_setting": 1}`), "test"); err == nil {
		t.Fatal("a key that was never a setting was saved")
	}
}
