//go:build windows

package osproc

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"unsafe"
)

func TestShellExecuteInfoStructSize(t *testing.T) {
	want := uintptr(112)
	if unsafe.Sizeof(uintptr(0)) == 4 {
		want = 60
	}
	if got := unsafe.Sizeof(shellExecuteInfo{}); got != want {
		t.Fatalf("sizeof(shellExecuteInfo) = %d, want %d", got, want)
	}
}

func TestFormatWindowsCommandLine(t *testing.T) {
	got := FormatWindowsCommandLine([]string{"hub", "setup", "--dir", `C:\Program Files\Persona\`, `say "hi"`})
	want := `hub setup --dir "C:\Program Files\Persona\\" "say \"hi\""`
	if got != want {
		t.Fatalf("FormatWindowsCommandLine = %q, want %q", got, want)
	}
}

func TestEnsureElevatedBehavior(t *testing.T) {
	oldElevated, oldRelaunch := isElevatedFunc, relaunchElevatedFunc
	t.Cleanup(func() {
		isElevatedFunc, relaunchElevatedFunc = oldElevated, oldRelaunch
	})

	// Already elevated: no relaunch.
	isElevatedFunc = func() bool { return true }
	relaunchElevatedFunc = func(string, []string, string) (int, error) {
		t.Fatal("should not relaunch when already elevated")
		return 0, nil
	}
	if restarted, code, err := EnsureElevated([]string{"run"}); err != nil || restarted || code != 0 {
		t.Fatalf("elevated = (%v, %d, %v), want (false, 0, nil)", restarted, code, err)
	}
	if err := RequireElevated(); err != nil {
		t.Fatalf("RequireElevated when elevated: %v", err)
	}

	// Unelevated + opt-out via PERSONA_NO_ELEVATE=1: no relaunch and RequireElevated passes.
	isElevatedFunc = func() bool { return false }
	t.Setenv(noElevateEnv, "1")
	if restarted, code, err := EnsureElevated([]string{"run"}); err != nil || restarted || code != 0 {
		t.Fatalf("opt-out = (%v, %d, %v), want (false, 0, nil)", restarted, code, err)
	}
	if err := RequireElevated(); err != nil {
		t.Fatalf("RequireElevated with opt-out: %v", err)
	}

	// Unelevated without opt-out: relaunches and propagates exit code.
	t.Setenv(noElevateEnv, "")
	var gotArgs []string
	relaunchElevatedFunc = func(_ string, args []string, _ string) (int, error) {
		gotArgs = slices.Clone(args)
		return 7, nil
	}
	restarted, code, err := EnsureElevated([]string{"hub", "run"})
	if err != nil || !restarted || code != 7 {
		t.Fatalf("unelevated = (%v, %d, %v), want (true, 7, nil)", restarted, code, err)
	}
	if !slices.Equal(gotArgs, []string{"hub", "run"}) {
		t.Fatalf("relaunch args = %v", gotArgs)
	}
	if err := RequireElevated(); err == nil || !strings.Contains(err.Error(), "administrator privileges are required") {
		t.Fatalf("RequireElevated unelevated = %v, want administrator error", err)
	}

	// Relaunch error bubbles up.
	wantErr := errors.New("uac cancelled")
	relaunchElevatedFunc = func(string, []string, string) (int, error) { return 0, wantErr }
	if restarted, _, err := EnsureElevated([]string{"run"}); restarted || !errors.Is(err, wantErr) {
		t.Fatalf("relaunch err = (%v, %v), want (false, %v)", restarted, err, wantErr)
	}
}

func TestCommandElevationDispatch(t *testing.T) {
	oldElevated, oldRelaunch := isElevatedFunc, relaunchElevatedFunc
	t.Cleanup(func() {
		isElevatedFunc, relaunchElevatedFunc = oldElevated, oldRelaunch
	})
	t.Setenv(noElevateEnv, "")
	isElevatedFunc = func() bool { return false }

	var relaunches int
	relaunchElevatedFunc = func(string, []string, string) (int, error) {
		relaunches++
		return 0, nil
	}

	// Hub: run (default and explicit) and setup relaunch; version/doctor/help do not.
	for _, tc := range []struct {
		args        []string
		wantRestart bool
	}{
		{nil, true},
		{[]string{"run"}, true},
		{[]string{"setup", "--yes"}, true},
		{[]string{"setup", "--help"}, false},
		{[]string{"doctor"}, false},
		{[]string{"version"}, false},
	} {
		restarted, _, err := EnsureHubElevation(tc.args, tc.args)
		if err != nil || restarted != tc.wantRestart {
			t.Fatalf("EnsureHubElevation(%v) = (%v, %v), want restart=%v", tc.args, restarted, err, tc.wantRestart)
		}
	}

	// Node: --attach relaunches, --stdio requires inherited elevation, doctor/help do not.
	if restarted, _, err := EnsureNodeElevation([]string{"node", "--attach"}, []string{"--attach"}); err != nil || !restarted {
		t.Fatalf("node --attach = (%v, %v), want restart", restarted, err)
	}
	if _, _, err := EnsureNodeElevation([]string{"node", "--stdio"}, []string{"--stdio"}); err == nil {
		t.Fatal("node --stdio should require elevation when unelevated")
	}
	if restarted, _, err := EnsureNodeElevation([]string{"node", "doctor"}, []string{"doctor"}); err != nil || restarted {
		t.Fatalf("node doctor = (%v, %v), want no-op", restarted, err)
	}

	// Assistant: child mode requires inherited elevation; service mode relaunches; north-star is read-only.
	t.Setenv("PERSONA_ASSISTANT_DEPLOY", "")
	if _, _, err := EnsureAssistantElevation([]string{"assistant"}, nil); err == nil {
		t.Fatal("assistant child should require elevation when unelevated")
	}
	if restarted, _, err := EnsureAssistantElevation([]string{"assistant", "north-star"}, []string{"north-star"}); err != nil || restarted {
		t.Fatalf("assistant north-star = (%v, %v), want no-op", restarted, err)
	}
	t.Setenv("PERSONA_ASSISTANT_DEPLOY", "service")
	if restarted, _, err := EnsureAssistantElevation([]string{"assistant"}, nil); err != nil || !restarted {
		t.Fatalf("assistant service = (%v, %v), want restart", restarted, err)
	}

	// Manager: run/install/uninstall relaunch; status and install --check do not.
	if restarted, _, err := EnsureManagerElevation([]string{"run"}, []string{"run"}); err != nil || !restarted {
		t.Fatalf("manager run = (%v, %v), want restart", restarted, err)
	}
	if restarted, _, err := EnsureManagerElevation([]string{"install", "--builtin", "--check"}, []string{"install", "--builtin", "--check"}); err != nil || restarted {
		t.Fatalf("manager install --check = (%v, %v), want no-op", restarted, err)
	}
	if restarted, _, err := EnsureManagerElevation([]string{"status"}, []string{"status"}); err != nil || restarted {
		t.Fatalf("manager status = (%v, %v), want no-op", restarted, err)
	}

	// Link: install/uninstall/run/supervise relaunch; status/version/help do not.
	for _, cmd := range []string{"install", "uninstall", "run", "supervise"} {
		if restarted, _, err := EnsureLinkElevation([]string{cmd}); err != nil || !restarted {
			t.Fatalf("link %s = (%v, %v), want restart", cmd, restarted, err)
		}
	}
	if restarted, _, err := EnsureLinkElevation([]string{"status"}); err != nil || restarted {
		t.Fatalf("link status = (%v, %v), want no-op", restarted, err)
	}
	if relaunches == 0 {
		t.Fatal("expected relaunches to be invoked")
	}
}
