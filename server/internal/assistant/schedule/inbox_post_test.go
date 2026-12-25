package schedule

import (
	"encoding/json"
	"testing"
)

func TestInboxModeArgs(t *testing.T) {
	for in, want := range map[string]string{"": InboxOff, "off": InboxOff, "every": InboxEvery} {
		if got, err := inboxArg(in); err != nil || got != want {
			t.Errorf("inboxArg(%q) = %q, %v", in, got, err)
		}
	}
	for _, bad := range []string{"always", "worthy"} {
		if _, err := inboxArg(bad); err == nil {
			t.Errorf("an unknown setting %q is refused", bad)
		}
	}
	raw := map[string]json.RawMessage{"inbox": json.RawMessage(`"every"`)}
	if m, has, err := inboxIn(raw); err != nil || !has || m != InboxEvery {
		t.Errorf("inboxIn: %q %v %v", m, has, err)
	}
	if _, has, err := inboxIn(map[string]json.RawMessage{}); has || err != nil {
		t.Errorf("a body without it leaves it: %v %v", has, err)
	}
	if _, _, err := inboxIn(map[string]json.RawMessage{"inbox": json.RawMessage(`null`)}); err == nil {
		t.Error("null is refused")
	}
	if err := checkInbox("sometimes"); err == nil {
		t.Error("checkInbox")
	}
}
