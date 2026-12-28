package agentguard

import (
	"encoding/json"
	"testing"
)

// Runtimes that fill in every field of a schema they listed earlier send an empty task with a plain message.
func TestOnlyATaskThatSaysSomethingAssignsWork(t *testing.T) {
	t.Parallel()
	for raw, want := range map[string]bool{
		``: false, `null`: false, `{}`: false,
		`{"title":" ","done_when":[],"todo_id":"","check_in":null,"supervisor":false}`: false,
		`{"title":"Fix it"}`: true, `{"done_when":["merged"]}`: true, `{"todo_id":"todo_1"}`: true, `{"supervisor":true}`: true,
		`{"check_in":20}`: true, `"Fix it"`: true, `[]`: true,
	} {
		if got := AssignsWork(json.RawMessage(raw)); got != want {
			t.Errorf("AssignsWork(%s) = %v", raw, got)
		}
	}
}
