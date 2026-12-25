package assistant

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// The browser preferences are persona_settings' ui.* keys: listed, described with their schema, changed at once with a
// receipt the change can be reverted by, the change being the route's (the same document, a new revision, every app
// told), and the routes are the assistant's.
func TestUIPrefsSettingsKeys(t *testing.T) {
	f := newFakeHub().withMachine()
	s := newTestService(t, f)
	r := &registryTool{t: t, s: s}
	listed, isErr := r.call(`{"action":"list","prefix":"ui."}`)
	for _, key := range []string{"ui.theme", "ui.terminal.font_size", "ui.terminal.cursor_style", "ui.terminal.wrap", "ui.layout.sidebar_width",
		"ui.diff.mode", "ui.lists.todos_grouping", "ui.model_favorites"} {
		if isErr || !strings.Contains(listed, key+" get,set") {
			t.Errorf("list ui.: %s lacks %s", listed, key)
		}
	}
	described, isErr := r.call(`{"action":"describe","key":"ui.terminal.font_size"}`)
	if isErr || !strings.Contains(described, "Schema: ") || !strings.Contains(described, `"maximum":20`) ||
		!strings.Contains(described, "Risk: normal") || !strings.Contains(described, "Applies: every open app, at once.") ||
		!strings.Contains(described, "revert_token") {
		t.Fatalf("describe: %s", described)
	}
	if got := r.get("ui.theme"); got != "null" {
		t.Fatalf("unset theme reads %q", got)
	}
	if out, isErr := r.call(`{"action":"set","key":"ui.theme","value":"blue"}`); !isErr {
		t.Fatalf("an unknown theme was taken: %s", out)
	}
	dry, isErr := r.call(`{"action":"set","key":"ui.theme","value":"dark","dry_run":true}`)
	if isErr || !strings.Contains(dry, `"dry_run":true`) || r.get("ui.theme") != "null" {
		t.Fatalf("dry run: %s", dry)
	}
	out, isErr := r.call(`{"action":"set","key":"ui.theme","value":"dark"}`)
	if isErr || !strings.Contains(out, i18n.T(i18n.En, "assistant-uiprefs.title_theme")) || !strings.Contains(out, "\nreceipt: ") {
		t.Fatalf("set: %s", out)
	}
	var receipt struct {
		Before, After, Applies string
		RevertToken            string `json:"revert_token"`
	}
	if err := json.Unmarshal([]byte(out[strings.Index(out, "receipt: ")+len("receipt: "):]), &receipt); err != nil ||
		receipt.Before != "null" || receipt.After != "dark" || receipt.Applies != "every open app, at once" || receipt.RevertToken == "" {
		t.Fatalf("receipt %+v (%v) in %s", receipt, err, out)
	}
	w := boardCall(s, "GET", "/api/v1/ui/prefs", "", roleFull)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"revision":1`) || !strings.Contains(w.Body.String(), `"theme":"dark"`) {
		t.Fatalf("GET /api/v1/ui/prefs: %d %s", w.Code, w.Body)
	}
	f.mu.Lock()
	told := slices.Contains(f.events, "ui_prefs")
	f.mu.Unlock()
	if !told {
		t.Fatal("the apps were not told")
	}
	if out, isErr := r.call(`{"action":"revert","value":"` + receipt.RevertToken + `"}`); isErr || r.get("ui.theme") != "null" {
		t.Fatalf("revert: %s (theme %s)", out, r.get("ui.theme"))
	}
	w = boardCall(s, "PUT", "/api/v1/ui/prefs", `{"revision":0,"prefs":{"theme":"light"}}`, roleFull)
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), `"code":"ui_prefs_stale"`) {
		t.Fatalf("a stale PUT: %d %s", w.Code, w.Body)
	}
	if w = boardCall(s, "GET", "/api/v1/navigation", "", roleFull); w.Code != http.StatusOK {
		t.Fatalf("GET /api/v1/navigation: %d", w.Code)
	}
}

// navigationHub keeps what the service broadcasts, whole.
type navigationHub struct {
	*fakeHub
	mu   sync.Mutex
	sent []map[string]any
}

func (h *navigationHub) Broadcast(ctx context.Context, b Broadcast) {
	var m map[string]any
	_ = json.Unmarshal(b.Message, &m)
	h.mu.Lock()
	h.sent = append(h.sent, m)
	h.mu.Unlock()
	h.fakeHub.Broadcast(ctx, b)
}

func navigationService(t *testing.T, st Store) (*Service, *navigationHub) {
	t.Helper()
	h := &navigationHub{fakeHub: &fakeHub{}}
	o := Options{Hub: h, Logf: testLogf(t)}
	if st != nil {
		o.Store = func() Store { return st }
	}
	return New(o), h
}
