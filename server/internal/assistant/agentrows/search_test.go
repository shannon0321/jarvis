package agentrows

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestSearchBoundsHistoryAndKeepsMetadataMatches(t *testing.T) {
	online := assistantwire.Device{ID: "box", Online: true}
	var rows []Row
	for i := range maxHistories + 2 {
		rows = append(rows, Row{Machine: online, Session: proto.Session{SessionID: fmt.Sprint(i)}})
	}
	rows = append(rows, Row{Machine: assistantwire.Device{ID: "offline"}, Session: proto.Session{SessionID: "metadata", LastText: "Golden compass"}})
	var reads atomic.Int32
	search := NewSearch("Golden compass", func(ctx context.Context, machine, method string, input, output any) error {
		reads.Add(1)
		deadline, ok := ctx.Deadline()
		if !ok || time.Until(deadline) > historyWait || machine != "box" || method != assistantwire.DeviceSessionItems {
			t.Errorf("history read not bounded: %v %s %s", deadline, machine, method)
		}
		params := input.(map[string]any)
		if params["limit"] != historyItems || params["lazy_images"] != true {
			t.Errorf("history parameters: %v", params)
		}
		body := `{"items":[{"kind":"tool_result","text":"golden compass"}]}`
		if params["session_id"] == "1" {
			body = `{"items":[{"kind":"text","role":"user","text":"compass"},{"kind":"text","role":"assistant","text":"GOLDEN"}]}`
		}
		return json.Unmarshal([]byte(body), output)
	})
	got, partial := search.Filter(t.Context(), rows)
	if reads.Load() != maxHistories || !partial || len(got) != 2 ||
		got[0].Session.SessionID != "1" || got[1].Session.SessionID != "metadata" {
		t.Fatalf("reads=%d partial=%t matches=%v", reads.Load(), partial, got)
	}
	if err := json.Unmarshal([]byte(`{"items":[],"ignored":"`+strings.Repeat("x", historyBytes)+`"}`), new(searchPage)); err == nil {
		t.Fatal("accepted a history page over the byte limit")
	}
}

// An Agent's to-do is part of its metadata: its id or its title's words find it, and no history is read, even on a
// computer that is off line.
func TestSearchMatchesTheToDoOfARow(t *testing.T) {
	off := assistantwire.Device{ID: "offline"}
	rows := []Row{
		{Machine: off, Session: proto.Session{SessionID: "worker"}, TodoID: "todo_abc123", TodoTitle: "修复登录崩溃"},
		{Machine: off, Session: proto.Session{SessionID: "other"}, TodoID: "todo_def456", TodoTitle: "Export job"},
		{Machine: off, Session: proto.Session{SessionID: "none"}},
	}
	search := func(query string) (ids []string, partial bool) {
		got, partial := NewSearch(query, func(context.Context, string, string, any, any) error {
			t.Fatal("a metadata match read a history")
			return nil
		}).Filter(t.Context(), rows)
		for _, r := range got {
			ids = append(ids, r.Session.SessionID)
		}
		return ids, partial
	}
	for query, want := range map[string]string{"todo_abc123": "worker", "登录崩溃": "worker", "EXPORT job": "other"} {
		if ids, _ := search(query); len(ids) != 1 || ids[0] != want {
			t.Errorf("%q found %v, want %s", query, ids, want)
		}
	}
}
