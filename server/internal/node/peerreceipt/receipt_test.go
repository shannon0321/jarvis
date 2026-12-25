package peerreceipt

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestReservationSurvivesRestartAndContainsNoInput(t *testing.T) {
	dir := t.TempDir()
	now := time.Now
	const msg = "00000000-0000-4000-8000-000000000001"
	writer := New(dir, now)
	if old, err := writer.Reserve("session", "private-input", msg); err != nil || old != "" {
		t.Fatalf("first reservation = %q, %v", old, err)
	}
	reader := New(dir, now)
	if got := reader.Lookup("session", "private-input"); got != msg {
		t.Fatalf("restored native id = %q", got)
	}
	if got, err := reader.Reserve("session", "private-input", "different"); got != msg || err != nil {
		t.Fatalf("duplicate = %q, %v", got, err)
	}
	if got := reader.Lookup("another-session", "private-input"); got != "" {
		t.Fatalf("receipt crossed sessions: %q", got)
	}
	b, err := os.ReadFile(reader.path)
	if err != nil || strings.Contains(string(b), "private-input") {
		t.Fatalf("private input leaked: %v", err)
	}
	st, err := os.Stat(reader.path)
	if err != nil || st.Mode().Perm()&0o077 != 0 {
		t.Fatalf("receipt file is not private: %v", err)
	}
	later := New(dir, func() time.Time { return now().Add(retention + time.Second) })
	if got := later.Lookup("session", "private-input"); got != "" {
		t.Fatalf("expired reservation returned %q", got)
	}
	if _, err := later.Reserve("session", "another-input", msg); err != nil {
		t.Fatal(err)
	}
	rows, err := later.read()
	if err != nil || len(rows) != 1 {
		t.Fatalf("expired entry survived cleanup: %v %v", rows, err)
	}
}

func TestObservationRequiresAnExactNativeIDOrRelay(t *testing.T) {
	const id = "00000000-0000-4000-8000-000000000001"
	const other = "00000000-0000-4000-8000-000000000002"
	for _, tc := range []struct {
		name, lines string
		want        proto.InputReceipt
	}{
		{"same content without an ID", `{"type":"queue-operation","operation":"enqueue","content":"check the build"}`, proto.InputReceipt{}},
		{"unattributed held notice", `{"type":"system","subtype":"informational","content":"Held peer message — from Persona"}`, proto.InputReceipt{}},
		{"another message expired", `{"type":"system","subtype":"peer_message_hold","lane":"socket","message_uuid":"` + other + `","state":"dropped","outcome":"expired"}`, proto.InputReceipt{}},
		{"held", `{"type":"system","subtype":"peer_message_hold","lane":"socket","message_uuid":"` + id + `","state":"held","cause":"no-mode-asserted"}`, proto.InputReceipt{State: proto.InputHeld, Reason: proto.InputReasonBypass}},
		{"expired", `{"type":"system","subtype":"peer_message_hold","lane":"socket","message_uuid":"` + id + `","state":"dropped","outcome":"expired"}`, proto.InputReceipt{State: proto.InputExpired, Reason: proto.InputReasonExpired}},
		{"queued", `{"type":"queue-operation","operation":"enqueue","commandUuid":"` + id + `"}`, proto.InputReceipt{State: proto.InputAccepted}},
		{"native user line", `{"type":"user","origin":{"kind":"peer","msg_id":"` + id + `","body":"check the build"}}`, proto.InputReceipt{State: proto.InputVisible}},
		{"relay replay", `{"type":"user","message":{"content":[{"type":"text","text":"relay:input-1"}]}}`, proto.InputReceipt{State: proto.InputVisible}},
		{"assistant quotes relay", `{"type":"assistant","message":{"content":[{"type":"text","text":"relay:input-1"}]}}`, proto.InputReceipt{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "native.jsonl")
			if err := os.WriteFile(path, []byte(tc.lines+"\n"), 0o600); err != nil {
				t.Fatal(err)
			}
			got := Observe(path, id, "input-1", func(text string) string {
				relay, _ := strings.CutPrefix(text, "relay:")
				return relay
			})
			if got != tc.want {
				t.Errorf("receipt = %+v, want %+v", got, tc.want)
			}
		})
	}
	if got, _ := readLongLine(bufio.NewReader(strings.NewReader("tail\n")), []byte("head")); string(got) != "headtail\n" {
		t.Fatalf("long line %q", got)
	}
}
