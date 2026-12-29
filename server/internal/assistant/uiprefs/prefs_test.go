package uiprefs

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	wire "github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

func prefsCall(h *harness, method, body string) (int, map[string]any) {
	return h.call(method, "/api/v1/ui/prefs", body, roleFull)
}

// Before anything is saved the document is revision 0 with nothing set; a change made on it is saved at revision 1,
// answered and told to every app whole, and a change made on an older revision is refused with ui_prefs_stale.
func TestPrefsRevisions(t *testing.T) {
	t.Parallel()
	st := newMemStore()
	h := newHarness(t, st)
	if code, got := prefsCall(h, "GET", ""); code != http.StatusOK || got["revision"] != 0.0 || len(got["prefs"].(map[string]any)) != 0 {
		t.Fatalf("GET before any: %d %v", code, got)
	}
	first := `{"revision":0,"prefs":{"theme":"dark","terminal":{"font_size":15,"cursor_style":"bar","key_bar":false},"unknown":1}}`
	code, got := prefsCall(h, "PUT", first)
	prefs, _ := got["prefs"].(map[string]any)
	if code != http.StatusOK || got["revision"] != 1.0 || prefs["theme"] != "dark" || got["updated_at"] != "2026-01-02T03:04:05Z" {
		t.Fatalf("PUT: %d %v", code, got)
	}
	if _, kept := prefs["unknown"]; kept {
		t.Fatalf("a field the manager does not know is kept: %v", prefs)
	}
	sent := h.take()
	if len(sent) != 1 || sent[0]["type"] != "ui_prefs" || sent[0]["revision"] != 1.0 ||
		sent[0]["prefs"].(map[string]any)["terminal"].(map[string]any)["font_size"] != 15.0 {
		t.Fatalf("told %v", sent)
	}
	if _, has := sent[0]["prefs"].(map[string]any)["layout"]; has {
		t.Fatalf("a group with nothing set is told: %v", sent[0])
	}

	// another app's change on revision 0 came too late
	code, got = h.call("PUT", "/api/v1/ui/prefs", `{"revision":0,"prefs":{"theme":"light"}}`, roleFull)
	if code != http.StatusConflict || got["code"] != wire.UIPrefsStale {
		t.Fatalf("stale PUT: %d %v", code, got)
	}
	if sent := h.take(); len(sent) != 0 {
		t.Fatalf("a refused change told %v", sent)
	}
	// it reads again and makes its change on revision 1
	_, now := prefsCall(h, "GET", "")
	if now["revision"] != 1.0 || now["prefs"].(map[string]any)["theme"] != "dark" {
		t.Fatalf("GET: %v", now)
	}
	if code, got = prefsCall(h, "PUT", `{"revision":1,"prefs":{"theme":"light","terminal":{"font_size":15,"cursor_style":"bar","key_bar":false}}}`); code != http.StatusOK || got["revision"] != 2.0 {
		t.Fatalf("PUT on revision 1: %d %v", code, got)
	}
	// the same document again changes nothing: no new revision, nobody told
	h.take()
	if code, got = prefsCall(h, "PUT", `{"revision":2,"prefs":{"terminal":{"key_bar":false,"cursor_style":"bar","font_size":15},"theme":"light","layout":{}}}`); code != http.StatusOK || got["revision"] != 2.0 {
		t.Fatalf("the same again: %d %v", code, got)
	}
	if sent := h.take(); len(sent) != 0 {
		t.Fatalf("no change told %v", sent)
	}
	if code, _ := h.call("PUT", "/api/v1/ui/prefs", `{"revision":2,"prefs":{"theme":"dark"}}`, roleAnswer); code != http.StatusForbidden {
		t.Fatalf("an answer-only device: %d", code)
	}

	// a manager started again on the database reads the same document
	again := newHarness(t, st)
	if _, got := prefsCall(again, "GET", ""); got["revision"] != 2.0 || got["prefs"].(map[string]any)["theme"] != "light" {
		t.Fatalf("after a restart: %v", got)
	}
}

// Every field is checked; a document with one wrong field is refused whole and changes nothing.
func TestPrefsValidation(t *testing.T) {
	t.Parallel()
	h := newHarness(t, newMemStore())
	if code, _ := prefsCall(h, "PUT", `{"revision":0,"prefs":{"theme":"dark","diff":{"mode":"split","whitespace":true,"code_wrap":true},`+
		`"layout":{"sidebar_collapsed":true,"sidebar_width":300,"panel_width":720},"lists":{"todos_grouping":"folder","machines_view":"files"},`+
		`"terminal":{"appearance":"light","wrap":true,"cursor_blink":true},`+
		`"model_favorites":{"agent":[{"uid":"f1","provider":"example","model":"example-large","effort":"high","fast":true}]}}}`); code != http.StatusOK {
		t.Fatalf("a whole valid document: %d", code)
	}
	h.take()
	many := make([]string, favoritesMost+1)
	for i := range many {
		many[i] = fmt.Sprintf(`{"uid":"f%d","provider":"example","model":"m"}`, i)
	}
	for _, bad := range []string{
		`{"revision":1}`,
		`{"revision":1,"prefs":null}`,
		`{"revision":1,"prefs":{"theme":"blue"}}`,
		`{"revision":1,"prefs":{"theme":1}}`,
		`{"revision":1,"prefs":{"terminal":{"font_size":8}}}`,
		`{"revision":1,"prefs":{"terminal":{"font_size":21}}}`,
		`{"revision":1,"prefs":{"terminal":{"font_size":13.5}}}`,
		`{"revision":1,"prefs":{"terminal":{"cursor_style":"beam"}}}`,
		`{"revision":1,"prefs":{"terminal":{"appearance":"system"}}}`,
		`{"revision":1,"prefs":{"terminal":{"wrap":"yes"}}}`,
		`{"revision":1,"prefs":{"layout":{"sidebar_width":100}}}`,
		`{"revision":1,"prefs":{"layout":{"panel_width":5000}}}`,
		`{"revision":1,"prefs":{"diff":{"mode":"side"}}}`,
		`{"revision":1,"prefs":{"lists":{"todos_grouping":"date"}}}`,
		`{"revision":1,"prefs":{"lists":{"machines_view":"procs"}}}`,
		`{"revision":1,"prefs":{"model_favorites":{"agent":[{"uid":"f1","provider":"example"}]}}}`,
		`{"revision":1,"prefs":{"model_favorites":{"agent":[{"uid":"f1","provider":"example","model":"m"},{"uid":"f1","provider":"example","model":"n"}]}}}`,
		`{"revision":1,"prefs":{"model_favorites":{"assistant":[{"uid":"f1","provider":" example","model":"m"}]}}}`,
		`{"revision":1,"prefs":{"model_favorites":{"assistant":[{"uid":"f1","provider":"example","model":"m\n"}]}}}`,
		`{"revision":1,"prefs":{"model_favorites":{"agent":[` + strings.Join(many, ",") + `]}}}`,
	} {
		if code, _ := prefsCall(h, "PUT", bad); code != http.StatusBadRequest {
			t.Errorf("PUT %.90s: %d, want 400", bad, code)
		}
	}
	if sent := h.take(); len(sent) != 0 {
		t.Fatalf("refused documents told %v", sent)
	}
	if _, got := prefsCall(h, "GET", ""); got["revision"] != 1.0 || got["prefs"].(map[string]any)["theme"] != "dark" {
		t.Fatalf("refused documents changed it: %v", got)
	}
	// without a database it reads as nothing set, and a change says why it is refused
	bare := newHarness(t, nil)
	if code, got := prefsCall(bare, "GET", ""); code != http.StatusOK || got["revision"] != 0.0 {
		t.Fatalf("GET without a database: %d %v", code, got)
	}
	if code, _ := prefsCall(bare, "PUT", `{"revision":0,"prefs":{"theme":"dark"}}`); code != http.StatusServiceUnavailable {
		t.Fatalf("PUT without a database: %d", code)
	}
}

// persona_settings' leaves: one per field, each read and changed through the document (a new revision, told to every
// app), null unsetting it, a wrong value refused before anything changes.
func TestSettingsLeaves(t *testing.T) {
	t.Parallel()
	h := newHarness(t, newMemStore())
	ctx := context.Background()
	byKey := map[string]Setting{}
	for _, s := range h.d.Settings() {
		if s.About == "" || s.Value == "" || s.Applies == "" || !json.Valid(s.Schema) || s.Title(i18n.En) == "" || s.Title(i18n.ZhHans) == s.Title(i18n.En) {
			t.Errorf("%s is not described: %+v", s.Key, s)
		}
		byKey[s.Key] = s
	}
	if len(byKey) != len(leaves()) || byKey["ui.terminal.font_size"].Key == "" || byKey["ui.model_favorites"].Key == "" {
		t.Fatalf("keys: %v", byKey)
	}
	size := byKey["ui.terminal.font_size"]
	if v, err := size.Get(ctx); err != nil || v != nil {
		t.Fatalf("unset: %v %v", v, err)
	}
	for _, bad := range []string{`8`, `"15"`, `15.5`, `true`} {
		if _, err := size.Decode(json.RawMessage(bad)); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
	v, err := size.Decode(json.RawMessage(`15`))
	if err != nil || size.Write(ctx, v) != nil {
		t.Fatalf("set: %v", err)
	}
	if got, _ := size.Get(ctx); got != 15 {
		t.Fatalf("after set: %v", got)
	}
	sent := h.take()
	if len(sent) != 1 || sent[0]["revision"] != 1.0 || sent[0]["prefs"].(map[string]any)["terminal"].(map[string]any)["font_size"] != 15.0 {
		t.Fatalf("told %v", sent)
	}
	theme := byKey["ui.theme"]
	if v, _ := theme.Decode(json.RawMessage(`"dark"`)); theme.Write(ctx, v) != nil {
		t.Fatal("theme")
	}
	// null unsets a leaf: its group goes with its last field
	if v, err := size.Decode(json.RawMessage(`null`)); err != nil || v != nil || size.Write(ctx, v) != nil {
		t.Fatalf("null: %v %v", v, err)
	}
	doc, _ := h.d.Prefs(ctx)
	if doc.Revision != 3 || doc.Prefs.Terminal != nil || doc.Prefs.Theme == nil || *doc.Prefs.Theme != "dark" {
		t.Fatalf("document: %+v", doc)
	}
	fav := byKey["ui.model_favorites"]
	if _, err := fav.Decode(json.RawMessage(`{"agent":[{"uid":"a","provider":"p","model":"m","extra":1}]}`)); err == nil {
		t.Fatal("an unknown field of a setup was accepted")
	}
	if v, err := fav.Decode(json.RawMessage(`{"assistant":[{"uid":"a","provider":"p","model":"m"}]}`)); err != nil || fav.Write(ctx, v) != nil {
		t.Fatalf("favourites: %v", err)
	}
	got, _ := fav.Get(ctx)
	if m, ok := got.(wire.UIModelFavorites); !ok || len(m.Assistant) != 1 || m.Agent == nil {
		t.Fatalf("favourites read back as %#v", got)
	}
}

func TestLegacyFavoriteEditKeepsExplicitSpeed(t *testing.T) {
	h := newHarness(t, newMemStore())
	put := func(body, expected string) {
		t.Helper()
		code, doc := prefsCall(h, "PUT", body)
		if code != http.StatusOK {
			t.Fatalf("PUT preferences: %d %v", code, doc)
		}
		favorites := doc["prefs"].(map[string]any)["model_favorites"].(map[string]any)["agent"].([]any)
		if got := favorites[0].(map[string]any)["speed"]; got != expected {
			t.Fatalf("favorite speed = %v, want %q", got, expected)
		}
	}
	put(`{"revision":0,"prefs":{"model_favorites":{"agent":[{"uid":"a","provider":"example","model":"small","speed":"ultrafast"}]}}}`, "ultrafast")
	put(`{"revision":1,"prefs":{"model_favorites":{"agent":[{"uid":"a","provider":"example","model":"small","effort":"high"},{"uid":"b","provider":"example","model":"other"}]}}}`, "ultrafast")
	put(`{"revision":2,"prefs":{"model_favorites":{"agent":[{"uid":"a","provider":"example","model":"small","speed":"standard","effort":"high"}]}}}`, "standard")
}
