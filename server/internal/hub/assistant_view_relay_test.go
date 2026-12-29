package hub

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/sdk/go/wire"
	"github.com/shannon0321/jarvis/server/internal/db"
	"github.com/shannon0321/jarvis/server/internal/db/dbtest"
	"github.com/shannon0321/jarvis/server/internal/db/hubstore"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
)

func TestAssistantInlineCardActionSurvivesHTTPBusRelay(t *testing.T) {
	connection := dbtest.Path(t)
	ctx := context.Background()
	database, err := db.Open(ctx, connection, db.AllSets)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(database.Close)
	h := newTestHub(t)
	h.store = hubstore.New(database)
	mgr := managerstore.New(database)
	connectAssistant(t, h, mgr)
	mux := h.routes()
	for _, item := range []string{"item", "trusted#0", "escaped%value?"} {
		t.Run(item, func(t *testing.T) {
			conversation := "relay-" + randomHex(8)
			key := wire.AssistantBlockKey(item, 1)
			at := time.Now().UTC()
			view := json.RawMessage(`{"fallback":"Choose","sections":[{"items":[{"type":"button","title":"Yes","action":{"id":"yes","reply":"Selected"}}]}]}`)
			block := managerstore.AssistantViewBlockRow{Conversation: conversation, Key: key, MachineID: "example-machine", ItemID: item, Index: 1, View: view, CreatedAt: at}
			if _, err := mgr.RegisterAssistantViewBlock(ctx, block); err != nil {
				t.Fatal(err)
			}
			action := managerstore.AssistantViewActionRow{Conversation: conversation, Key: key, MachineID: block.MachineID, Action: "yes", ClientMsgID: "client", MessageID: "relay-message-" + conversation, Text: "Selected", At: at}
			if _, first, err := mgr.BeginAssistantViewAction(ctx, action, 1); err != nil || !first {
				t.Fatalf("reserve: %v %v", first, err)
			}
			path := "/api/v1/assistant/conversations/" + conversation + "/views/" + url.PathEscape(key) + "/actions"
			status, body := call(t, mux, "POST", path, h.cfg.Token, `{"action":"yes","client_msg_id":"client"}`)
			if status != http.StatusOK {
				t.Fatalf("relay: %d %v", status, body)
			}
			got, ok := body["action"].(map[string]any)
			if !ok || got["key"] != key || got["client_msg_id"] != "client" {
				t.Fatalf("key changed through relay: %v", body)
			}
		})
	}
}
