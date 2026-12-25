package launchpolicy

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestLauncherSettingsAreLocalAndKeepBothBypassLists(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	base := []string{"ALL_PROXY=socks5://old.example.com:80", "http_proxy=http://old.example.com", "NO_PROXY=a.example.com, localhost", "no_proxy=b.example.com", "KEEP=value"}
	before := slices.Clone(base)
	if err := os.WriteFile(filepath.Join(root, Filename), []byte(`{
		"tunnel":{"strip_proxy_env":true,"env":{"LABEL":"a 'quoted' value"}},
		"web":{"proxy":"http://proxy.example.com:80","env":{"no_proxy":"extra.example.com","MODE":"first"}},
		"direct":{"env":{"all_proxy":"socks5://proxy.example.com:80"}}
	}`), 0600); err != nil {
		t.Fatal(err)
	}
	run := func(name string) []string {
		t.Helper()
		got, err := Apply(root, name, base)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got := run("tunnel"); !slices.Equal(got, []string{base[2], base[3], "KEEP=value", "LABEL=a 'quoted' value"}) {
		t.Fatalf("tunnel: %q", got)
	}
	for _, name := range []string{"direct", "web", "other"} {
		got := run(name)
		want := "a.example.com,localhost,b.example.com,"
		if name == "web" {
			want += "extra.example.com,"
		}
		want += "127.0.0.1,::1"
		if !slices.Contains(got, "no_proxy="+want) || !slices.Contains(got, "NO_PROXY="+want) {
			t.Fatalf("%s bypass: %q", name, got)
		}
		again, err := Apply(root, name, got)
		if err != nil || !slices.Equal(got, again) {
			t.Fatalf("second application: %q %v", again, err)
		}
	}
	for _, k := range []string{"HTTP_PROXY", "http_proxy", "HTTPS_PROXY", "https_proxy"} {
		if got := run("web"); !slices.Contains(got, k+"=http://proxy.example.com:80") || slices.Contains(got, base[0]) {
			t.Fatal(got)
		}
	}
	if !slices.Equal(base, before) {
		t.Fatal("changed parent environment")
	}
	var b bytes.Buffer
	if err := WriteShell(&b, []string{root, "tunnel"}, base); err != nil || !strings.Contains(b.String(), `export LABEL='a '"'"'quoted'"'"' value'`) || strings.Contains(b.String(), "KEEP") {
		t.Fatalf("exports: %q %v", b.String(), err)
	}
}

func TestNoProxyDefaultsAndInvalidSettings(t *testing.T) {
	t.Parallel()
	root := t.TempDir()
	for _, key := range []string{"http_proxy", "HTTPS_PROXY", "all_proxy", "ALL_PROXY", "HTTP_PROXY", "https_proxy"} {
		got, err := Apply(root, "example", []string{key + "=http://proxy.example.com"})
		if err != nil || !slices.Contains(got, "NO_PROXY=127.0.0.1,localhost,::1") || !slices.Contains(got, "no_proxy=127.0.0.1,localhost,::1") {
			t.Fatalf("%s: %q %v", key, got, err)
		}
	}
	base := []string{"PATH=/bin", "NO_PROXY=custom"}
	if got, err := Apply(root, "example", base); err != nil || !slices.Equal(got, base) {
		t.Fatal(got, err)
	}
	for _, bad := range []string{`{"proxy":"bad"}`, `{"env":{"HOME":"wrong"}}`, `{"env":{"PERSONA_REAL_HOME":"wrong"}}`, `{"env":{"a;echo":"wrong"}}`, `{"strip_proxy":true}`} {
		if err := os.WriteFile(filepath.Join(root, Filename), []byte(`{"example":`+bad+`}`), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := Apply(root, "example", base); err == nil || strings.Contains(err.Error(), "wrong") {
			t.Fatalf("bad config: %v", err)
		}
	}
}
