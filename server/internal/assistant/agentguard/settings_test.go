package agentguard

import (
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

func TestCheckSendSettings(t *testing.T) {
	t.Parallel()
	if err := CheckSendSettings("agy", nil, "gemini-4-neon-xhigh", "high"); err != nil {
		t.Fatalf("valid agy settings: %v", err)
	}
	if err := CheckSendSettings("codex", nil, "gpt-5", "xhigh"); err != nil {
		t.Fatalf("valid codex effort: %v", err)
	}
	if err := CheckSendSettings("agy", nil, "bad model!", ""); err == nil || !strings.Contains(err.Error(), "invalid model") {
		t.Fatalf("expected invalid model error, got %v", err)
	}
	if err := CheckSendSettings("claude", nil, "", "turbo"); err == nil || !strings.Contains(err.Error(), "invalid effort") {
		t.Fatalf("expected invalid effort error, got %v", err)
	}
}

func TestSettingsOnlyCheck(t *testing.T) {
	t.Parallel()
	idle := proto.Session{Status: proto.StatusDone, State: proto.StateIdle}
	if err := SettingsOnlyCheck("Ops Bot", "workbox", idle, false, false, false); err != nil {
		t.Fatalf("idle agent should allow settings-only update: %v", err)
	}
	for _, tc := range []struct {
		name string
		sess proto.Session
		stop bool
		want string
	}{
		{"stopped", idle, true, "not running"},
		{"offline", proto.Session{Status: proto.StatusOffline}, false, "not running"},
		{"status working", proto.Session{Status: proto.StatusWorking}, false, "busy"},
		{"state working", proto.Session{Status: proto.StatusIdle, State: proto.StateWorking}, false, "busy"},
		{"needs you", proto.Session{Status: proto.StatusIdle, State: proto.StateNeedsYou}, false, "busy"},
		{"blocked", proto.Session{Status: proto.StatusBlocked}, false, "busy"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			err := SettingsOnlyCheck("Ops Bot", "workbox", tc.sess, tc.stop, false, false)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want substring %q", err, tc.want)
			}
		})
	}
	if err := SettingsOnlyCheck("Ops Bot", "workbox", idle, false, true, false); err == nil {
		t.Fatal("expected refusal when task is set")
	}
}

func TestSettingsModeParamsAndReceipt(t *testing.T) {
	t.Parallel()
	p := SettingsModeParams("agy-123", "gemini-4-neon-xhigh", "")
	if p["session_id"] != "agy-123" || p["model"] != "gemini-4-neon-xhigh" || p["effort"] != nil {
		t.Fatalf("unexpected params: %+v", p)
	}
	r := SettingsOnlyReceipt("Ops Bot", "workbox", "gemini-4-neon-xhigh", "high")
	if !strings.Contains(r, "model=gemini-4-neon-xhigh, effort=high") || !strings.Contains(r, "No message was sent") {
		t.Fatalf("unexpected receipt: %q", r)
	}
}
