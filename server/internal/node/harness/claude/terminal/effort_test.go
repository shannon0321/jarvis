package terminal

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/host"
)

func TestPromptEmpty(t *testing.T) {
	t.Parallel()
	for screen, want := range map[string]bool{
		"────\n❯ \n────\n  ? for shortcuts":                                         true,
		"────\n❯ Try \"create a util logging.py that...\"\n────\n  ? for shortcuts": true,
		"────\n❯ half-typed draft\n────\n  ? for shortcuts":                         false,
		"no prompt here": false,
	} {
		if got := PromptEmpty(screen); got != want {
			t.Errorf("PromptEmpty(%q) = %v", screen, got)
		}
	}
}

// Claude Code 2.1.206's /effort is a slider (←/→, Enter), not the list with "for this session only".
func TestEffortPickerAndOutcome(t *testing.T) {
	t.Parallel()
	b, err := os.ReadFile(filepath.Join("..", "..", "..", "testdata", "claude-2.1.206-effort-slider-46.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if got := effortPicker(string(b)); got != "slider" {
		t.Fatalf("slider: %q", got)
	}
	if got := effortPicker("Choose effort\n  ● high  for this session only (s)"); got != "list" {
		t.Fatalf("list: %q", got)
	}
	if got := effortPicker("❯ \n  ⏸ manual mode on"); got != "" {
		t.Fatalf("none: %q", got)
	}
	// Claude Code 2.1.330 (#13534): Enter saves the level as the default for new sessions, "s" keeps it to this session.
	for name, footer := range map[string]string{
		"one line":   "  ←/→ to adjust · s to use this session only · Enter to save · Esc to cancel",
		"wrapped":    "  ←/→ to adjust · s to use this session\n  only · Enter to save · Esc to\n  cancel",
		"bare hints": "  ←/→ adjust · s use this session only · enter save · esc cancel",
	} {
		if got := effortPicker(effortSlider330(footer)); got != "session-slider" {
			t.Errorf("2.1.330 %s: %q", name, got)
		}
	}
	// Already on the session's own level: Enter says it only uses it for this session, and there is no "s".
	if got := effortPicker(effortSlider330("  ←/→ to adjust · Enter to use this session only · Esc to cancel")); got != "slider" {
		t.Fatalf("2.1.330 Enter for this session: %q", got)
	}
	// After it closes, the confirmation is not the picker.
	if got := effortPicker("❯ /effort\n  ⎿  Set effort level to medium (this session only)\n\n❯ "); got != "" {
		t.Fatalf("closed: %q", got)
	}
	// A launcher's CLAUDE_CODE_EFFORT_LEVEL wins over the session's: told, not claimed as done.
	env := "❯ /effort\n  ⎿  CLAUDE_CODE_EFFORT_LEVEL=max overrides\n     this session — clear it and xhigh takes\n     over"
	if err := EffortOutcome(env, "xhigh"); err == nil || !strings.Contains(err.Error(), "CLAUDE_CODE_EFFORT_LEVEL=max") {
		t.Fatalf("env override: %v", err)
	}
	if err := EffortOutcome("  ⎿  Set effort level to high (this session)", "high"); err != nil {
		t.Fatalf("set: %v", err)
	}
	if err := EffortOutcome("  ⎿  Set effort level to medium (this session only): Balanced", "auto"); err != nil {
		t.Fatalf("auto takes whichever level is the default: %v", err)
	}
	if err := EffortOutcome("❯ /effort\n  ⎿  Cancelled\n", "auto"); err == nil {
		t.Fatal("cancelled should not count as auto confirmed")
	}
	if err := EffortOutcome("❯ \n", "low"); err == nil {
		t.Fatal("nothing said: should not count as changed")
	}
}

// effortSlider330 is Claude Code 2.1.330's /effort slider with `footer` as its key hints.
func effortSlider330(footer string) string {
	return "❯ /effort\n\n  Effort\n  ──────────▲\n  low     medium     high     xhigh      max     ultracode\n  " + effortPickerDefault +
		"\n\n" + footer + "\n"
}

func TestEffortPickerKeys(t *testing.T) {
	t.Parallel()
	// The picker opens on the session's level; 6 lefts reach low (past ultracode on the slider), then one right per slot.
	for level, rights := range map[string]int{"low": 0, "medium": 1, "high": 2, "xhigh": 3, "max": 4} {
		keys := effortPickerKeys(level)
		if len(keys) != 6+rights || slices.ContainsFunc(keys[:6], func(k string) bool { return k != "left" }) ||
			slices.ContainsFunc(keys[6:], func(k string) bool { return k != "right" }) {
			t.Errorf("%s: %v", level, keys)
		}
	}

}

type effortPaneFixture struct {
	draft   bool
	screens []string
	keys    []string
	prompts []string
}

func (f *effortPaneFixture) Read(context.Context, string, string, int) (string, error) {
	frame := f.screens[0]
	f.screens = f.screens[1:]
	return frame, nil
}

func (f *effortPaneFixture) Keys(_ context.Context, _ string, keys ...string) error {
	f.keys = append(f.keys, keys...)
	return nil
}

func (*effortPaneFixture) Agent(context.Context, string) (*host.Agent, error) {
	return nil, host.ErrNoAgent
}

func (*effortPaneFixture) Foreground(context.Context, string) []string { return nil }
func (*effortPaneFixture) ShellInFront(context.Context, string) bool   { return false }

func (f *effortPaneFixture) HasDraft(context.Context, string) (bool, error) {
	return f.draft, nil
}

func (*effortPaneFixture) CanTypeText(string) bool { return false }

func (f *effortPaneFixture) Prompt(_ context.Context, _ string, text string) error {
	f.prompts = append(f.prompts, text)
	return nil
}

func (*effortPaneFixture) Text(context.Context, string, string) error {
	panic("fixture accepts whole submissions")
}

type immediateEffortClock struct{}

func (immediateEffortClock) Now() time.Time                       { return time.Time{} }
func (immediateEffortClock) After(time.Duration) <-chan time.Time { return nil }
func (immediateEffortClock) Sleep(time.Duration)                  {}

func TestSetEffortConfirmsForThisSessionAndPreservesDrafts(t *testing.T) {
	t.Parallel()
	t.Run("session-specific slider", func(t *testing.T) {
		pane := &effortPaneFixture{screens: []string{
			effortSlider330("←/→ to adjust · s to use this session only · Enter to save"),
			"⎿ Set effort level to high (this session)",
		}}
		terminal := New(pane, immediateEffortClock{}, t.Logf)
		if err := terminal.SetEffort(t.Context(), "pane", "high", pane); err != nil {
			t.Fatal(err)
		}
		want := []string{"left", "left", "left", "left", "left", "left", "right", "right", "s"}
		if !slices.Equal(pane.prompts, []string{"/effort"}) || !slices.Equal(pane.keys, want) {
			t.Fatalf("prompts %v, keys %v, want /effort and %v", pane.prompts, pane.keys, want)
		}
	})
	t.Run("pending draft", func(t *testing.T) {
		pane := &effortPaneFixture{draft: true}
		terminal := New(pane, immediateEffortClock{}, t.Logf)
		if err := terminal.SetEffort(t.Context(), "pane", "high", pane); err == nil {
			t.Fatal("effort change was accepted with a draft")
		}
		if len(pane.prompts) != 0 || len(pane.keys) != 0 {
			t.Fatalf("pending draft received prompts %v, keys %v", pane.prompts, pane.keys)
		}
	})
}
