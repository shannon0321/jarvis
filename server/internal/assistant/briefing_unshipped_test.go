package assistant

import (
	"context"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/schedule"
	"github.com/shannon0321/jarvis/server/internal/i18n"
)

// finished puts a to-do that closed at at with its delivery at state ("" none).
func (e *briefEnv) finished(id, title, state, pr string, at time.Time, change func(*Todo)) {
	t := &Todo{ID: id, Title: title, Origin: "conv1", DoneAt: &at, PRURL: pr}
	if state != "" {
		t.Delivery = &TodoDelivery{State: state}
	}
	if change != nil {
		change(t)
	}
	putTestTodo(e.s, t)
}

// The brief's `unshipped` rows: the fixture is also what web/src/views/assistant/Brief.test.tsx reads.
func TestBriefAsksOnceAboutFinishedWorkThatIsNotLive(t *testing.T) {
	ctx := context.Background()
	e := newBriefEnv(t)
	now := time.Date(2026, 11, 7, 1, 0, 0, 0, time.UTC)
	at := func(min int) time.Time { return time.Date(2026, 11, 7, 0, min, 0, 0, time.UTC) }
	const pr = "https://git.example.com/o/r/pull/7"
	e.finished("todo_off", "新的搜索", deliveryOff, "", at(10), nil)
	e.finished("todo_merged", "整理导出", deliveryMerged, "", at(20), nil)
	e.finished("todo_pr", "修登录崩溃", deliveryPR, pr, at(30), nil)
	e.finished("todo_live", "已经上线", deliveryLive, pr, at(30), nil)
	e.finished("todo_plain", "没什么要发", "", "", at(30), nil)
	e.finished("todo_seen", "看过了", deliveryMerged, "", at(30), func(t *Todo) { seen := at(40); t.SeenAt = &seen })
	e.finished("todo_cancelled", "取消了", deliveryMerged, "", at(30), func(t *Todo) { when := at(30); t.CancelledAt = &when })
	e.finished("todo_old", "很早做完的", deliveryMerged, "", now.Add(-briefDigestFirst-time.Minute), nil)

	e.s.briefStart(ctx, schedule.Task{ID: "morning", Facts: true}, now)
	f := e.s.brief.Attach("morning", "s1").Facts

	raw, err := os.ReadFile("testdata/brief_unshipped.json")
	if err != nil {
		t.Fatal(err)
	}
	var want, got map[string]any
	if err := json.Unmarshal(raw, &want); err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(f.body(e.s, "早报"))
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(body, &got); err != nil {
		t.Fatal(err)
	}
	for key, v := range want {
		if !reflect.DeepEqual(got[key], v) {
			t.Errorf("body %s:\n got %v\nwant %v", key, got[key], v)
		}
	}

	f.l = i18n.Lang("en")
	plain := e.s.briefPlainWithHeader(f, "Morning", "", "")
	for _, line := range []string{"**Finished, not live yet (3)**", "1. 修登录崩溃 · Not merged · " + pr, "2. 整理导出 · Merged, not live", "3. 新的搜索 · Live, off by default"} {
		if !strings.Contains(plain, line) {
			t.Errorf("plain text misses %q:\n%s", line, plain)
		}
	}
	if counts := f.countsIn(f.l); !strings.Contains(counts, "not live 3") {
		t.Errorf("counts: %q", counts)
	}
	if text := f.modelText(); !strings.Contains(text, "Finished but not live: 3.") || !strings.Contains(text, "  - 整理导出") {
		t.Errorf("model text:\n%s", text)
	}

	// Asked once: the next briefing does not list them again, and says nothing of them anywhere.
	e.s.briefStart(ctx, schedule.Task{ID: "evening", Facts: true}, now.Add(11*time.Hour))
	f = e.s.brief.Attach("evening", "s2").Facts
	f.l = i18n.Lang("en")
	body, err = json.Marshal(f.body(e.s, "Evening"))
	if err != nil {
		t.Fatal(err)
	}
	for _, said := range []string{string(body), f.modelText(), e.s.briefPlainWithHeader(f, "Evening", "", ""), f.countsIn(f.l)} {
		if lower := strings.ToLower(said); strings.Contains(lower, "unshipped") || strings.Contains(lower, "not live") {
			t.Errorf("asked again:\n%s", said)
		}
	}
}

func TestBriefUnshippedIsCutLikeTheOtherSections(t *testing.T) {
	e := newBriefEnv(t)
	now := e.clk.Now()
	for i := range briefRowsMax + 2 {
		e.finished("todo_"+string(rune('a'+i)), "work", deliveryMerged, "", now.Add(-time.Duration(i+1)*time.Minute), nil)
	}
	rows, total := e.s.briefUnshippedAt(context.Background(), now.Add(-time.Hour), now)
	if len(rows) != briefRowsMax || total != briefRowsMax+2 || rows[0].ID != "todo_a" {
		t.Fatalf("%d rows of %d, first %q", len(rows), total, rows[0].ID)
	}
}
