package managercli

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/clitext"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/manager"
	"github.com/shannon0321/jarvis/server/internal/update"
)

// A flag mistake in a manager command ends with exit 2 and, on stderr, the flag's message and then the usage; a bare
// usage mistake prints the usage only, -h exits 0 with nothing more, and any other error is the caller's.
func TestManagerExit(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PERSONA_HOME", filepath.Join(home, ".persona"))
	var stdout bytes.Buffer
	err := manager.Main(context.Background(), update.Build{}, []string{"capabilities", "--bogus"}, &stdout)
	var stderr bytes.Buffer
	code, done := managerExit(err, &stderr)
	if !done || code != 2 || stdout.Len() != 0 {
		t.Fatalf("capabilities --bogus: exit %d (done %v), stdout %q; want exit 2 and nothing on stdout", code, done, stdout.String())
	}
	if got := stderr.String(); !strings.HasPrefix(got, "flag provided but not defined: -bogus\n") || !strings.Contains(got, "manager join") {
		t.Fatalf("stderr %q: want the flag's message, then the usage", got)
	}

	stderr.Reset()
	if code, done := managerExit(manager.ErrUsage, &stderr); !done || code != 2 || !strings.HasPrefix(stderr.String(), "usage:\n") {
		t.Fatalf("bare usage mistake: exit %d (done %v), stderr %q; want exit 2 and the usage only", code, done, stderr.String())
	}
	stderr.Reset()
	if code, done := managerExit(manager.ErrHelp, &stderr); !done || code != 0 || stderr.Len() != 0 {
		t.Fatalf("help: exit %d (done %v), stderr %q; want exit 0 and nothing", code, done, stderr.String())
	}
	if _, done := managerExit(errors.New("boom"), &stderr); done || stderr.Len() != 0 {
		t.Fatalf("another error was handled here (stderr %q); it is the caller's", stderr.String())
	}
}

func TestManagerExitSpeaksTheTerminalLanguage(t *testing.T) {
	for _, tc := range []struct {
		name, setting, language, rejected string
	}{
		{name: "en", setting: "en", language: "en", rejected: "The hub rejected this install code: it is invalid, expired (10 minutes), or already used. Get a new code for this assistant in the app"},
		{name: "zh-Hans", setting: "zh-Hans", language: "zh-Hans", rejected: "hub 不认这个安装码：它不对、过期了（10 分钟）或者已经用过；在 App 里给这个助手重新拿一个"},
		{name: "unknown", setting: "ko", language: "en", rejected: "The hub rejected this install code: it is invalid, expired (10 minutes), or already used. Get a new code for this assistant in the app"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("HOME", home)
			t.Setenv("PERSONA_HOME", filepath.Join(home, ".persona"))
			t.Setenv("PATH", t.TempDir())
			for _, name := range i18n.TerminalEnv {
				t.Setenv(name, "")
			}
			t.Setenv("PERSONA_LANG", tc.setting)

			hub := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusUnauthorized)
			}))
			t.Cleanup(hub.Close)
			var stdout, stderr bytes.Buffer
			err := manager.Main(context.Background(), update.Build{}, []string{"join", hub.URL, "mi_good"}, &stdout)
			code, done := managerExit(err, &stderr)
			if !done || code != 2 || stdout.Len() != 0 || stderr.String() != tc.rejected+"\n" {
				t.Fatalf("configuration error: exit %d (done %v), stdout %q, stderr %q", code, done, stdout.String(), stderr.String())
			}

			stderr.Reset()
			code, done = managerExit(manager.ErrUsage, &stderr)
			wantUsage := clitext.Named(manager.Usage(i18n.Lang(tc.language)))
			if !done || code != 2 || stderr.String() != wantUsage {
				t.Fatalf("usage: exit %d (done %v), stderr %q; want %q", code, done, stderr.String(), wantUsage)
			}
			stderr.Reset()
			if code, done := managerExit(manager.ErrHelp, &stderr); !done || code != 0 || stderr.Len() != 0 {
				t.Fatalf("help: exit %d (done %v), stderr %q", code, done, stderr.String())
			}
		})
	}
}
