package assistant

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func inboxRetryPeer(t *testing.T, s *Service, todo Todo, sid string) Todo {
	t.Helper()
	if err := s.linkTodoAgent(context.Background(), todo.ID, "box", sid, "Peer", "/code/app", "codex"); err != nil {
		t.Fatal(err)
	}
	return todoNow(s, todo.ID)
}

func inboxRetryPages(f *fakeHub, pages map[string][]proto.Item) {
	f.answerNode(DeviceSessionItems, func(_ string, params json.RawMessage) (any, error) {
		var p struct {
			Session string `json:"session_id"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, err
		}
		return map[string]any{"items": pages[p.Session]}, nil
	})
}

func TestInboxNoOutputSettlementReadsTheTriggeringRecipient(t *testing.T) {
	for _, peerStatus := range []string{proto.StatusIdle, proto.StatusWorking} {
		t.Run(peerStatus, func(t *testing.T) {
			s, f, todo := inboxRetryService(t, nil)
			s.inboxToAgent(context.Background(), inboxRetryEvent(todo.ID, "review-1"))
			sent := sentToAgent(f)
			prompt, before := sent[len(sent)-1], len(sent)
			inboxRetryPeer(t, s, todo, "s2")
			first := turnRow(proto.StatusDone, 11, "")
			peer := turnRow(peerStatus, 20, "Unrelated work.")
			peer.SessionID, peer.UpdatedAt = "s2", first.UpdatedAt.Add(time.Minute)
			page := turnPage("empty-1", "", true)
			page[0].Text = prompt
			inboxRetryPages(f, map[string][]proto.Item{"s1": page, "s2": turnPage("peer", "Unrelated work.", true)})
			f.setSessions("box", first, peer)
			s.taskWorking(context.Background(), "box", "s1")
			s.taskTurnSettled(context.Background(), "box", "s1")
			if got := failedInboxEvents(s); len(sentToAgent(f)) != before || len(got) != 1 || got[0].Session != "s1" {
				t.Fatalf("the peer’s newer transcript hid the failure: new sends=%d, failures=%+v", len(sentToAgent(f))-before, got)
			}
		})
	}
}
