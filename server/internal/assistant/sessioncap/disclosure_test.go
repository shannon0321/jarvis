package sessioncap

import (
	"maps"
	"testing"
)

func TestAGuestDeclaresItsGrantAndTheFloorGoesFirst(t *testing.T) {
	t.Parallel()
	if got := CoreRanks(Guest, KindGuest, []string{"lark_chats", "lark_agent_reply"}); !maps.Equal(got,
		map[string]int{"lark_chats": 1, "lark_agent_reply": 2}) {
		t.Errorf("guest ranks %v", got)
	}
	// The floor ranks first whatever the table says, and only where the role has it.
	if got := CoreRanks(Main, KindMain, []string{"decision_get", "decision_request", "agent_read", "persona_settings"}); !maps.Equal(got,
		map[string]int{"persona_settings": 1, "agent_read": 2, "decision_request": 3}) {
		t.Errorf("main ranks %v", got)
	}
	if got := CoreRanks(Worker, KindWorker, []string{"watch_register"}); len(got) != 0 {
		t.Errorf("worker ranks %v", got)
	}
}
