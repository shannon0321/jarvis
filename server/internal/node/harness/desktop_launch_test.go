package harness

import (
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestDesktopTitleIsTheFirstLineOfTheFirstMessage(t *testing.T) {
	t.Parallel()
	long := strings.Repeat("长", desktopTitleMax+5)
	for _, c := range []struct{ prompt, want string }{
		{"  fix   the\tlogin page \nand more", "fix the login page"},
		{"\n\n  第二行开始\n", "第二行开始"},
		{long, strings.Repeat("长", desktopTitleMax) + "…"},
		{"   \n ", "report"},
	} {
		if got := DesktopLaunchTitle(c.prompt, filepath.Join("src", "report")); got != c.want {
			t.Errorf("%q: %q, want %q", c.prompt, got, c.want)
		}
	}
}

func TestDesktopLaunchEnvironmentIsolatesNativeProfiles(t *testing.T) {
	t.Parallel()
	env := []string{"PATH=sample", "CLAUDE_CONFIG_DIR=managed", "CODEX_HOME=managed",
		"ELECTRON_RUN_AS_NODE=1", "ASSISTANT_SETTING=private", "codex_home=lowercase"}
	want := []string{"PATH=sample"}
	if runtime.GOOS != "windows" {
		want = append(want, "codex_home=lowercase")
	}
	original := slices.Clone(env)
	if got := DesktopLaunchEnvironment(env, []string{"ASSISTANT_SETTING"}); !slices.Equal(got, want) {
		t.Errorf("desktop environment = %q, want %q", got, want)
	}
	if !slices.Equal(env, original) {
		t.Errorf("desktop launch changed the inherited environment: %q", env)
	}
}
