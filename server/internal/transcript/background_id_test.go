package transcript

import (
	"testing"
	"time"
)

// Claude Code starts a line with a moved command's notice, alone or after the output so far; output that quotes one
// (grep hits, a numbered Read, a test table) launched nothing and must not leave a task running (#9091).
func TestMovedToBackgroundOnlyAtALineStart(t *testing.T) {
	for _, c := range []struct{ name, result, want string }{
		{"whole result", "Command did not complete within its 120s timeout and was moved to the background (ID: b1). Output is being written to: /tmp/tasks/b1.output", "b1"},
		{"after output", "building…\nok  pkg 1.2s\nCommand did not complete within its 120s timeout and was moved to the background (ID: b2). Output is being written to: /tmp/tasks/b2.output", "b2"},
		{"cwd line after", "Command did not complete within its 600s timeout and was moved to the background (ID: b3). Output is being written to: /tmp/tasks/b3.output\nSession cwd remains /home/me/project", "b3"},
		{"by hand after output", "step 1\nCommand was manually backgrounded by user with ID: b4. Output is being written to: /tmp/tasks/b4.output", "b4"},
		{"grep hit", "internal/transcript/transcript_test.go:645:\t\t`{\"content\":\"Command was manually backgrounded by user with ID: bmk9rnfdz. Output is being written to: /tmp/x\"}`", ""},
		{"numbered Read", "    12\u2192\t\t{\"Command timed out and was moved to the background (ID: bmv1). Output is being written to: /tmp/x\", \"bmv1\"},", ""},
		{"test table", "\t{\"timed out\", \"Command did not complete within its 30s timeout and was moved to the background (ID: b1).\", false},", ""},
		{"log line", "08:42:11 RES Command did not complete within its 600s timeout and was moved to the background (ID: b2h25b10v).", ""},
	} {
		meta := &Meta{}
		meta.backgroundStarted("tu1", c.result, false, time.Unix(0, 0), ToolTaskEvidence{})
		want := 0
		if c.want != "" {
			want = 1
		}
		if len(meta.Background) != want || want == 1 && meta.Background[0].ID != c.want {
			t.Errorf("%s: background %+v, want %q", c.name, meta.Background, c.want)
		}
	}
}
