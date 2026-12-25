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
