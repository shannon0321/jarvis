package terminal

import (
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func screenFixture(t *testing.T, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "..", "screen", "testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestTrustKeys(t *testing.T) {
	t.Parallel()
	screen := func(lines ...string) string { return strings.Join(lines, "\n") }
	for _, tc := range []struct {
		name   string
		screen string
		want   []string
	}{
		{"cursor already on yes", screen(
			"Do you trust this folder?",
			"  > Yes, I trust this folder",
			"    No, exit",
		), []string{"enter"}},
		// "❯" sits on the Yes line here, so no movement is needed.
		{"numbered cursor on yes", screen(
			"Do you trust this folder?",
			"  ❯ 1. Yes, proceed",
			"    2. No, exit",
		), []string{"enter"}},
		{"cursor on no moves up", screen(
			"Do you trust this folder?",
			"   1. Yes, I trust this folder",
			"  ❯ 2. No, exit",
		), []string{"up", "enter"}},
		{"multi-step cursor", screen(
			"So, do you trust this folder?",
			"   1. Yes, I trust this folder",
			"   2. No, exit",
			"   3. Something else",
			"  ❯ 4. Another choice",
		), []string{"up", "up", "up", "enter"}},
		{"no dialog: empty screen", "", nil},
		{"no dialog: ready prompt", "⏺ Hello\n> \n  ? for shortcuts", nil},
		{"no dialog: no yes option rendered yet", "Do you trust this folder?", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := trustKeys(tc.screen); !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("screen %q: got %#v, want %#v", tc.screen, got, tc.want)
			}
		})
	}
}

func TestInputBoxVisible(t *testing.T) {
	t.Parallel()
	visible := []string{
		"⏺ done\n\n> \n  ? for shortcuts",
		"  shift+tab to cycle",
		"mode: bypass permissions",
		"esc to interrupt",
		"────\n❯ \n────\n  ⏸ manual mode on · ← for agents", // 2.1.206, default permission mode
	}
	for _, s := range visible {
		if !inputBoxVisible(s) {
			t.Fatalf("should be visible: %q", s)
		}
	}
	for _, s := range []string{"", "Compiling…", "⏺ Reading file", "Downloading"} {
		if inputBoxVisible(s) {
			t.Fatalf("should not be visible: %q", s)
		}
	}
}

// A machine whose Claude Code has never run shows the first-run theme picker with the cursor already on the first
// choice, so accepting it is one Enter (2.1.318, "Choose the text style that looks best with your terminal").
func TestThemePickerAcceptKeys(t *testing.T) {
	t.Parallel()
	screen := strings.Join([]string{
		"╭──────────────────────────────────────────────╮",
		"│ Choose the text style that looks best with   │",
		"│ your terminal                                │",
		"│                                              │",
		"│ ❯ 1. Dark mode                               │",
		"│   2. Light mode                              │",
		"│   3. Dark mode (colorblind-friendly)         │",
		"│   4. Auto (match terminal)                   │",
		"╰──────────────────────────────────────────────╯",
	}, "\n")
	if got := themePickerKeys(screen); !reflect.DeepEqual(got, []string{"enter"}) {
		t.Fatalf("got %v", got)
	}

	// The cursor on a later choice walks back up to the first one.
	onLight := strings.Join([]string{
		"Choose the text style that looks best with your terminal",
		"  1. Dark mode",
		"❯ 2. Light mode",
		"  3. Auto (match terminal)",
	}, "\n")
	if got := themePickerKeys(onLight); !reflect.DeepEqual(got, []string{"up", "enter"}) {
		t.Fatalf("got %v", got)
	}
}

// Claude Code 2.1.318 on a fresh machine draws its choices without numbers, "Auto (match terminal)" first and the cursor
// on the default (screen fixture captured 2026-11-07). The numbered match never fired on it and the start timed out on
// this screen; Enter takes the highlighted choice.
func TestThemePickerUnnumberedChoices(t *testing.T) {
	t.Parallel()
	picker := screenFixture(t, "claude-2.1.318-theme-picker-120.txt")
	if got := themePickerKeys(picker); !reflect.DeepEqual(got, []string{"enter"}) {
		t.Fatalf("2.1.318 picker: got %v", got)
	}
	if got := firstRunKeys(picker); !reflect.DeepEqual(got, []string{"enter"}) {
		t.Fatalf("firstRunKeys on the picker: got %v", got)
	}
	// The list is drawn but not its cursor yet; the ❯ above the question is the shell prompt that ran claude.
	noCursor := strings.Join([]string{
		"❯ claude --settings /tmp/s.json",
		"Choose the text style that looks best with your terminal",
		"To change this later, run /theme",
		"",
		"    Auto (match terminal)",
		"    Dark mode",
	}, "\n")
	if got := themePickerKeys(noCursor); got != nil {
		t.Fatalf("no cursor in the list yet: got %v", got)
	}
}

// After the style picker a fresh 2.1.318 shows its security notes, which wait only for Enter.
func TestSecurityNotesKeys(t *testing.T) {
	t.Parallel()
	notes := screenFixture(t, "claude-2.1.318-security-notes-120.txt")
	if got := firstRunKeys(notes); !reflect.DeepEqual(got, []string{"enter"}) {
		t.Fatalf("security notes: got %v", got)
	}
	for _, screen := range []string{"", "⏺ done\n\n> \n  ? for shortcuts", "Press Enter to continue…", "Security notes: see below",
		screenFixture(t, "claude-2.1.318-theme-picker-120.txt")} {
		if got := securityNotesKeys(screen); got != nil {
			t.Fatalf("screen %q produced %v", screen, got)
		}
	}
}

// Anything that is not the theme picker produces no keys, so waitReady keeps polling instead of pressing Enter into
// a prompt that would send it as the first message.
func TestThemePickerNotShown(t *testing.T) {
	t.Parallel()
	for _, screen := range []string{
		"",
		"⏺ done\n\n> \n  ? for shortcuts",
		"Do you trust this folder?",
		"Choose the text style…", // a truncated render, before the question completes
		"Select login method:",
	} {
		if got := themePickerKeys(screen); got != nil {
			t.Fatalf("screen %q produced %v", screen, got)
		}
	}
}

// A first-run screen the node cannot complete by itself is named at once rather than after the whole timeout.
func TestFirstRunScreenAwaitingThePerson(t *testing.T) {
	t.Parallel()
	bypass := "WARNING: Claude Code running in Bypass Permissions mode\n❯ No, exit\n  Yes, I accept\nEnter to confirm · Esc to cancel"
	if got := firstRunScreen(bypass); !strings.Contains(got, "Bypass Permissions") || !strings.Contains(got, "default") {
		t.Fatalf("bypass confirmation must name the cause and the normal-mode remedy: %q", got)
	}
	if keys := firstRunKeys(bypass); keys != nil {
		t.Fatalf("bypass permission must not be accepted automatically: %v", keys)
	}
	login := strings.Join([]string{
		"Welcome to Claude Code",
		"Select login method:",
		"❯ 1. Claude account with subscription",
		"  2. Anthropic Console account",
	}, "\n")
	if got := firstRunScreen(login); !strings.Contains(got, "sign-in screen") {
		t.Fatalf("login screen: %q", got)
	}
	if got := firstRunScreen("Choose the text style that looks best with your terminal"); got != "" {
		t.Fatalf("the theme picker is handled, not reported: %q", got)
	}
	if got := firstRunScreen("⏺ done\n\n> \n  ? for shortcuts"); got != "" {
		t.Fatalf("a ready screen is not a first-run screen: %q", got)
	}
}

// Only Claude Code's Bypass Permissions confirmation gets keys, and they choose "Yes, I accept" wherever the cursor
// is. A permission, the trust dialog (whose other choice is "No, exit" too), a picker or a bare "Yes, I accept"
// without the warning get none.
func TestBypassConfirmKeys(t *testing.T) {
	t.Parallel()
	if got := bypassConfirmKeys(screenFixture(t, "claude-2.1.322-bypass-confirm-160.txt")); !slices.Equal(got, []string{"down", "enter"}) {
		t.Errorf("cursor on No: %v", got)
	}
	onYes := strings.Replace(strings.Replace(screenFixture(t, "claude-2.1.322-bypass-confirm-160.txt"), "❯ No, exit", "  No, exit", 1), "    Yes, I accept", "  ❯ Yes, I accept", 1)
	if got := bypassConfirmKeys(onYes); !slices.Equal(got, []string{"enter"}) {
		t.Errorf("cursor on Yes: %v", got)
	}
	for _, name := range []string{"claude-2.1.312-trust-162.txt", "claude-2.1.316-danger-placeholder-100.txt",
		"claude-2.1.312-model-picker-162.txt", "claude-2.1.312-empty-162.txt"} {
		if got := bypassConfirmKeys(screenFixture(t, name)); got != nil {
			t.Errorf("%s: %v", name, got)
		}
	}
	if got := bypassConfirmKeys("Do you want to proceed?\n❯ No, exit\n  Yes, I accept\nEnter to confirm · Esc to cancel"); got != nil {
		t.Errorf("no warning: %v", got)
	}
}
