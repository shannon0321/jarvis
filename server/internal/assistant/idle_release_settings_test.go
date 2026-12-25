package assistant

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// Nothing saved: the policy carries no release fields, so the node keeps 20 minutes for resource release.
// Each release field goes once its own setting is saved, and a value saved out of range (by hand) is left out.
func TestIdleReleasePolicyOnlyOnceSaved(t *testing.T) {
	ctx := context.Background()
	s := newTestService(t, newFakeHub().withMachine())
	got := s.idleCompactionPolicy(ctx)
	if got != (assistantwire.IdleCompaction{}) {
		t.Fatalf("default policy: %+v", got)
	}
	if raw, _ := json.Marshal(got); strings.Contains(string(raw), "release") {
		t.Fatalf("default policy sent release fields: %s", raw)
	}
	if s.settings(ctx).idleReleaseMinutes() != 20 {
		t.Fatalf("default release minutes: %d", s.settings(ctx).idleReleaseMinutes())
	}

	minutes := 45
	setSettings(t, s, func(v *Settings) { v.IdleReleaseMinutes = &minutes })
	if got := s.idleCompactionPolicy(ctx); got.ReleaseMinutes != minutes {
		t.Fatalf("saved minutes: %+v", got)
	}

	badMinutes := 60
	setSettings(t, s, func(v *Settings) { v.IdleReleaseMinutes = &badMinutes })
	if got := s.idleCompactionPolicy(ctx); got.ReleaseMinutes != 0 || got.ReleaseTokens != 0 || s.settings(ctx).idleReleaseMinutes() != 20 {
		t.Fatalf("out-of-range saved values: %+v, minutes in effect %d", got, s.settings(ctx).idleReleaseMinutes())
	}
}

func TestIdleReleaseSettingsToolAndAPI(t *testing.T) {
	ctx := context.Background()
	s := newTestService(t, newFakeHub().withMachine())
	tool := func(args string) (string, bool) {
		r := s.Tool(ctx, ToolCall{Name: "persona_settings", Arguments: json.RawMessage(args), MachineID: "server", SessionID: "c1"})
		return r.Content[0].Text, r.IsError
	}
	if got, _ := tool(`{"action":"get","key":"assistant.idle_release_minutes"}`); got != "20" {
		t.Fatalf("default: %q", got)
	}
	for _, v := range []string{"4", "56", "0", `"30"`, "2.5", "null"} {
		if out, isErr := tool(fmt.Sprintf(`{"action":"set","key":"assistant.idle_release_minutes","value":%s}`, v)); !isErr {
			t.Fatalf("invalid value %s accepted: %q", v, out)
		}
	}
	if len(s.pendingQuestions()) != 0 {
		t.Fatal("invalid values created approval cards")
	}
	if out, isErr := tool(`{"action":"set","key":"assistant.idle_release_minutes","value":20}`); isErr || len(s.pendingQuestions()) != 0 {
		t.Fatalf("the value in effect should be a no-op: %q error=%v", out, isErr)
	}
	wantSummary := i18n.T(i18n.En, "assistant-settings_tool.change_idle_release_minutes", i18n.Args{"before": 20, "after": 45})
	if out, isErr := tool(`{"action":"set","key":"assistant.idle_release_minutes","value":45}`); isErr || !strings.Contains(out, wantSummary) || len(s.pendingQuestions()) != 0 {
		t.Fatalf("valid change: %q (err=%v, want summary %q, pending=%d)", out, isErr, wantSummary, len(s.pendingQuestions()))
	}
	if got, _ := tool(`{"action":"get","key":"assistant.idle_release_minutes"}`); got != "45" || s.idleCompactionPolicy(ctx).ReleaseMinutes != 45 {
		t.Fatalf("applied value: %q, policy %+v", got, s.idleCompactionPolicy(ctx))
	}
	if settingTitles["assistant.idle_release_minutes"] != "title_idle_release_minutes" {
		t.Fatal("no title for assistant.idle_release_minutes")
	}

	put := func(body string) *httptest.ResponseRecorder {
		t.Helper()
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/v1/assistant", strings.NewReader(body)))
		return rec
	}
	for _, body := range []string{`{"idle_release_minutes":4}`, `{"idle_release_minutes":56}`, `{"idle_release_minutes":"30"}`, `{"idle_release_minutes":2.5}`} {
		if rec := put(body); rec.Code != http.StatusBadRequest {
			t.Fatalf("invalid PUT %s: %d %s", body, rec.Code, rec.Body.String())
		}
	}
	if rec := put(`{"idle_release_minutes":30}`); rec.Code != http.StatusOK || s.settings(ctx).idleReleaseMinutes() != 30 {
		t.Fatalf("valid PUT: %d %s", rec.Code, rec.Body.String())
	}
	if rec := put(`{"idle_auto_compact":true,"idle_auto_compact_minutes":45,"idle_auto_compact_tokens":300000,"cache_keepalive":true,"cache_keepalive_minutes":20,"cache_keepalive_max":3,"notes":"unrelated setting"}`); rec.Code != http.StatusOK || s.settings(ctx).idleReleaseMinutes() != 30 {
		t.Fatal("a partial PUT reset idle_release_minutes")
	}
	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/assistant", nil))
	var view map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &view); err != nil || view["idle_release_minutes"] != float64(30) || view["idle_auto_compact"] != false || view["cache_keepalive"] != false {
		t.Fatalf("view: %v %+v", err, view)
	}
}
