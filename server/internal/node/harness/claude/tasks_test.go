package claude

import (
	"encoding/json"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/hub/itemview"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestClaudeTaskUpdateKeepsNativeSummaryAndSilentInventory(t *testing.T) {
	t.Parallel()
	r := &Runtime{cfg: Config{Clock: fakeClock{}}}
	d := decoder{connection: &connection{Runtime: r}, s: r.newSession(launch{ID: sid}), tasks: make(map[string]string)}
	for _, line := range []string{
		`{"type":"system","subtype":"task_started","task_type":"local_bash","task_id":"checks","description":"Run tests"}`,
		`{"type":"system","subtype":"task_updated","task_id":"checks","patch":{"status":"completed"},"summary":"Tests completed"}`,
		`{"type":"system","subtype":"task_started","task_type":"local_agent","task_id":"review","description":"Review changes"}`,
		`{"type":"system","subtype":"task_notification","task_id":"review","status":"completed","summary":"Review ready"}`,
	} {
		var e envelope
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatal(err)
		}
		if _, _, reason := d.project(e, []byte(line)); reason != "" {
			t.Fatal(reason)
		}
	}

	wire := mustJSON(t, d.s.items[""])
	var items []proto.Item
	if err := json.Unmarshal([]byte(wire), &items); err != nil {
		t.Fatal(err)
	}
	want := []string{"", "Tests completed", "", "Review ready"}
	if len(items) != len(want) {
		t.Fatalf("task updates: %+v", items)
	}
	for i, it := range items {
		if it.Facets.Notice.Code != proto.NoticeCodeTaskUpdate || it.Text != want[i] {
			t.Fatalf("task update %d: %+v", i, it)
		}
	}
	// Localization must leave the whole row intact with or without diagnostic provenance.
	check := func() {
		before := mustJSON(t, items)
		for _, lang := range []i18n.Lang{i18n.En, i18n.ZhHans} {
			if got := mustJSON(t, itemview.Localize(lang, items)); got != before {
				t.Errorf("%s rewrote task updates: %s", lang, got)
			}
		}
	}
	check()
	for _, it := range items {
		it.Facets.Native = nil
	}
	check()
}
