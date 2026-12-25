package history

import (
	"encoding/json"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
)

func TestControlResultProjectsOnlySessionAddresses(t *testing.T) {
	raw := json.RawMessage(`{"session_id":"internal","future":9007199254740993,"session":{"machine_id":"box","session_id":"internal","trace":{"session_id":"native"}}}`)
	value, err := ControlResult(raw, assistantwire.SessionRef{MachineID: "public", SessionID: "chat"})
	if err != nil {
		t.Fatal(err)
	}
	out, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		ID      string `json:"session_id"`
		Future  int64
		Session struct {
			assistantwire.SessionRef
			Trace assistantwire.SessionRef
		}
		Machine *string `json:"machine_id"`
	}
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	if got.ID != "chat" || got.Machine != nil || got.Future != 9007199254740993 || got.Session.MachineID != "public" || got.Session.SessionID != "chat" || got.Session.Trace.SessionID != "native" {
		t.Fatalf("control result: %s", out)
	}
}
