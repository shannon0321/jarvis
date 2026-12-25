package proto

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestParseSessionIDKeepsOtherRecordsOut(t *testing.T) {
	t.Parallel()
	for _, ok := range []string{"work0001", " 5f0c7f4e-1b2a-4c55-9a8e-0f0e1c2d3b4a ", "s1", "agent@sub", "codex:thread.1"} {
		if id, err := ParseSessionID(ok); err != nil || string(id) != strings.TrimSpace(ok) {
			t.Errorf("%q: %q %v", ok, id, err)
		}
	}
	for _, bad := range []string{"", "  ", "todo_0a1b", "plan_1", "dec_2", "ix_3", "two words", "box/s1", strings.Repeat("a", 300)} {
		if id, err := ParseSessionID(bad); err == nil {
			t.Errorf("%q was accepted as %q", bad, id)
		}
	}
}

func TestResumeActorsSaysWhoMayResume(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		cause     StopCause
		delegated bool
		resumable bool
		want      string
	}{
		{StopIdle, true, true, `["owner","assistant","supervisor"]`},
		{StopExit, true, true, `["owner","assistant"]`},
		{StopExit, false, true, `["owner"]`},
		{StopUser, true, true, `["owner"]`},
		{StopIdle, true, false, `[]`},
	} {
		b, err := json.Marshal(ResumeActors(c.cause, c.delegated, c.resumable))
		if err != nil || string(b) != c.want {
			t.Errorf("%+v: %s %v", c, b, err)
		}
	}
	var caps SessionCapabilities
	if err := json.Unmarshal([]byte(`{"resume_by":["owner","robot"]}`), &caps); err != nil || !caps.ResumeBy.Has(ActorOwner) || caps.ResumeBy.Has(ActorAssistant) {
		t.Fatalf("%v %v", caps.ResumeBy.List(), err)
	}
	if b, _ := json.Marshal(SessionCapabilities{}); strings.Contains(string(b), "resume_by") {
		t.Fatalf("an unknown set was sent: %s", b)
	}
	var old SessionCapabilities
	if err := json.Unmarshal([]byte(`{}`), &old); err != nil || old.ResumeBy.Known() {
		t.Fatal("an older node's capabilities said who may resume")
	}
}
