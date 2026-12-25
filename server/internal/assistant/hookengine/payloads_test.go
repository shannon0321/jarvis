package hookengine

import (
	"encoding/json"
	"strings"
	"testing"
)

// An escalation's options are kept on one line each, the blank ones dropped, at most four; left out they stay out.
func TestReadEscalationKeepsItsOptionsTidy(t *testing.T) {
	a, err := ReadEscalation(json.RawMessage(`{"todo_id":"todo_1","reason":"Ship it?","options":["  Ship\non Friday ", "", "Wait"]}`))
	if err != nil || len(a.Options) != 2 || a.Options[0] != "Ship on Friday" || a.Options[1] != "Wait" {
		t.Fatalf("options: %q %v", a.Options, err)
	}
	if a, err := ReadEscalation(json.RawMessage(`{"todo_id":"todo_1","reason":"Ship it?"}`)); err != nil || len(a.Options) != 0 {
		t.Fatalf("no options: %q %v", a.Options, err)
	}
	if raw, _ := json.Marshal(Escalation{TodoID: "todo_1", Reason: "r"}); strings.Contains(string(raw), "options") {
		t.Fatalf("an escalation without options writes them: %s", raw)
	}
	if _, err := ReadEscalation(json.RawMessage(`{"todo_id":"todo_1","reason":"Which?","options":["a","b","c","d","e"]}`)); err == nil ||
		!strings.Contains(err.Error(), "at most 4") {
		t.Fatalf("five options: %v", err)
	}
	if _, err := ReadEscalation(json.RawMessage(`{"todo_id":"todo_1","options":["a"]}`)); err == nil || !strings.Contains(err.Error(), "reason is required") {
		t.Fatalf("no reason: %v", err)
	}
}
