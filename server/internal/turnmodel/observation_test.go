package turnmodel

import (
	"encoding/json"
	"testing"
)

// A read-only shell action counts as observation only as one plain command; a loop, a list or a word the shell would
// expand makes it something else.
func TestObservationToolReadsOneLiteralCommand(t *testing.T) {
	for command, want := range map[string]bool{
		"git status --short":                     true,
		`ls -la "src dir"`:                       true,
		"while true; do git status; done":        false,
		"git status && git push":                 false,
		"ls $HOME":                               false,
		"wc -l < server.log":                     false,
		"FOO=1 ls":                               false,
		"cat server.log":                         false,
		"gh pr checks 42 && sleep 5":             true, // polling
		"gh api -X PATCH repos/o/r/check-runs/1": false,
	} {
		input, _ := json.Marshal(map[string]string{"cmd": command})
		if got := IsObservationTool("exec_command", input); got != want {
			t.Errorf("%q: %v, want %v", command, got, want)
		}
	}
}
