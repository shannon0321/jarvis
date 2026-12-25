package node

import (
	"cmp"
	"context"
	"io"
	"log"
	"maps"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	claudeprofile "github.com/shannon0321/jarvis/server/internal/node/harness/claude/profile"

	"github.com/shannon0321/jarvis/server/internal/shellcmd"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// A provider's own environment (Env) goes last: it wins over what Persona sets, the shell's copy of each variable is
// dropped first, a proxy variable counts in both spellings, and an empty value sets a variable empty.
func TestLauncherEnvWinsAndClears(t *testing.T) {
	l := proto.ManagedLauncher{Name: "p", Kind: "api", BaseURL: "https://gw.example.com", Model: "m1",
		Env: "ANTHROPIC_MODEL=m2\n# a note\nexport FOO='bar baz'\nHTTP_PROXY=\nnot an assignment\nNO_PROXY=a\nno_proxy=b"}
	env := claudeProvider.Environment(l, "", "", false)
	if env["ANTHROPIC_MODEL"] != "m2" || env["FOO"] != "bar baz" {
		t.Errorf("env: model %q, FOO %q", env["ANTHROPIC_MODEL"], env["FOO"])
	}
	for _, k := range []string{"HTTP_PROXY", "http_proxy"} {
		if v, ok := env[k]; !ok || v != "" {
			t.Errorf("%s is not set empty: %q %v", k, v, ok)
		}
	}
	if env["NO_PROXY"] != "a" || env["no_proxy"] != "b" {
		t.Errorf("both spellings given: %q %q", env["NO_PROXY"], env["no_proxy"])
	}
	if _, ok := env["not an assignment"]; ok {
		t.Error("a line that is no assignment went in")
	}
	clear := envClearFor(l)
	for _, k := range []string{"FOO", "HTTP_PROXY", "http_proxy", "ANTHROPIC_MODEL"} {
		if !slices.ContainsFunc(clear, func(c string) bool {
			return c == k || strings.HasSuffix(c, "*") && strings.HasPrefix(k, strings.TrimSuffix(c, "*"))
		}) {
			t.Errorf("%s is not dropped from the shell: %q", k, clear)
		}
	}
	if !claudeprofile.HasProviderOverrides(proto.ManagedLauncher{Name: "e", Env: "FOO=1"}) {
		t.Error("a launcher with its own environment is not a provider")
	}
	// An assistant conversation decides its own thinking level; its compact window is the launcher's (#3066).
	main := claudeProvider.Environment(proto.ManagedLauncher{Name: "p", Kind: "api", Env: "CLAUDE_CODE_EFFORT_LEVEL=high\nCLAUDE_CODE_AUTO_COMPACT_WINDOW=5\nFOO=1"}, "", "", true)
	if _, ok := main["CLAUDE_CODE_EFFORT_LEVEL"]; ok || main["CLAUDE_CODE_AUTO_COMPACT_WINDOW"] != "5" || main["FOO"] != "1" {
		t.Errorf("main conversation: %v", main)
	}
	// An agent that is no Claude Code gets it too, over what Persona sets.
	codex := managedEnv(proto.ManagedLauncher{Name: "c", Agent: "codex", BaseURL: "https://a.example.com", Env: "OPENAI_BASE_URL=https://b.example.com\nFOO=1"})
	if !slices.Equal(codex, []string{"OPENAI_BASE_URL=https://b.example.com", "FOO=1"}) {
		t.Errorf("codex: %q", codex)
	}
}

// One rule for a line, the hub's (checkEnv) and the apps' too: "export" and any space after it, a byte-order mark,
// quotes, and a comment after an unquoted value.
func TestLauncherEnvLines(t *testing.T) {
	for line, want := range map[string][3]string{
		"export\tFOO=1":            {"FOO", "1", "ok"},
		"\uFEFFFOO=1":              {"FOO", "1", "ok"},
		"HTTP_PROXY= # off":        {"HTTP_PROXY", "", "ok"},
		`A="x # y" # z`:            {"A", "x # y", "ok"},
		"A='it''s'":                {"A", "it", "ok"},
		"B=p#q":                    {"B", "p#q", "ok"},
		"  # a note":               {"", "", "ok"},
		"export =1":                {"", "", "bad"},
		"1A=x":                     {"", "", "bad"},
		"no assignment":            {"", "", "bad"},
		"export FOO_BAR=a b":       {"FOO_BAR", "a b", "ok"},
		"exportFOO=1":              {"exportFOO", "1", "ok"},
		"FOO = spaced  ":           {"FOO", "spaced", "ok"},
		"PATH_LIKE=$HOME/bin:/usr": {"PATH_LIKE", "$HOME/bin:/usr", "ok"},
	} {
		k, v, ok := shellcmd.EnvAssignment(line)
		if got := [3]string{k, v, map[bool]string{true: "ok", false: "bad"}[ok]}; got != want {
			t.Errorf("%q: %q, want %q", line, got, want)
		}
	}
}

// A provider's proxy goes in both spellings: Node's fetch reads the lower-case one first, so a lower-case proxy in the
// user's settings would otherwise win. So does its bypass list: Claude Code's own check reads both, but the runtime
// under it takes no_proxy || NO_PROXY, so the shell's lower-case list would still win (#6238). With a proxy of its
// own, an empty list is set too.
func TestProviderProxyBothSpellings(t *testing.T) {
	env := claudeProvider.Environment(proto.ManagedLauncher{Name: "p", Kind: "api", Proxy: "http://proxy.example:3128", NoProxy: "gw.example.com"}, "", "", false)
	for _, k := range []string{"HTTP_PROXY", "HTTPS_PROXY", "http_proxy", "https_proxy"} {
		if env[k] != "http://proxy.example:3128" {
			t.Errorf("%s = %q", k, env[k])
		}
	}
	if env["NO_PROXY"] != "gw.example.com" || env["no_proxy"] != "gw.example.com" {
		t.Errorf("no proxy: %v", env)
	}
	env = claudeProvider.Environment(proto.ManagedLauncher{Name: "p", Kind: "api", Proxy: "http://proxy.example:3128"}, "", "", false)
	if v, ok := env["no_proxy"]; !ok || v != "" || env["NO_PROXY"] != "" {
		t.Errorf("its own proxy with no list: %v", env)
	}
	if _, ok := claudeProvider.Environment(proto.ManagedLauncher{Name: "p", Kind: "api"}, "", "", false)["no_proxy"]; ok {
		t.Error("following the computer's proxy with no list sets one")
	}
	shell := []string{"HTTPS_PROXY=p", "NO_PROXY=old", "no_proxy=old", "PATH=/bin"}
	if got := shellcmd.WithoutEnv(shell, envClearFor(proto.ManagedLauncher{Name: "p", Kind: "api", NoProxy: "gw.example.com"})); !slices.Equal(got, []string{"HTTPS_PROXY=p", "PATH=/bin"}) {
		t.Errorf("no proxy alone: %q", got)
	}
	// At launch the inherited lists go into the provider's (their hosts keep going direct for what Claude runs), each
	// host once: the user's settings' first, as Claude Code applies them over the shell's. One spelling given is both
	// spellings'; with two, each keeps its own.
	ours := []string{"NO_PROXY=gw.example.com", "no_proxy=gw.example.com", "PATH=/bin"}
	for _, tc := range []struct {
		user, shell  map[string]string
		upper, lower string
	}{
		{nil, map[string]string{"no_proxy": "localhost, .corp.example,GW.example.com"}, "gw.example.com,localhost,.corp.example", "gw.example.com,localhost,.corp.example"},
		{nil, map[string]string{"NO_PROXY": ".corp.example"}, "gw.example.com,.corp.example", "gw.example.com,.corp.example"},
		{nil, map[string]string{"no_proxy": "localhost", "NO_PROXY": ".corp.example"}, "gw.example.com,.corp.example", "gw.example.com,localhost"},
		{nil, map[string]string{}, "gw.example.com", "gw.example.com"},
		// The user's settings set NO_PROXY only: the runtime under Claude Code, reading no_proxy, keeps those hosts.
		{map[string]string{"NO_PROXY": "localhost,.corp.example"}, map[string]string{}, "gw.example.com,localhost,.corp.example", "gw.example.com,localhost,.corp.example"},
		{map[string]string{"NO_PROXY": ".corp.example"}, map[string]string{"no_proxy": "localhost", "NO_PROXY": "shell.example"}, "gw.example.com,.corp.example", "gw.example.com,localhost"},
	} {
		got := claudeprofile.WithInheritedNoProxy(ours, func(k string) string { return cmp.Or(tc.user[k], tc.shell[k]) })
		if want := []string{"NO_PROXY=" + tc.upper, "no_proxy=" + tc.lower, "PATH=/bin"}; !slices.Equal(got, want) {
			t.Errorf("user %v, shell %v: %q", tc.user, tc.shell, got)
		}
	}
	if got := shellcmd.MergeNoProxy("a.example", "*"); got != "*" {
		t.Errorf("a list with *: %q", got)
	}
}

// Only a provider that follows the computer's proxy adds its bypass list to the computer's (#6238). One with a proxy
// of its own, in its fields or its environment, brings its whole list, as one whose environment sets the list does:
// the computer's "*", or the gateway in its list, would turn the provider's proxy off. "*" is no proxy at all.
func TestOnlyAFollowingProviderMergesItsBypassList(t *testing.T) {
	follow := proto.ManagedLauncher{Name: "p", Kind: "api", NoProxy: "gw.example.com"}
	for _, tc := range []struct {
		name string
		l    proto.ManagedLauncher
		want bool
	}{
		{"follow", follow, true},
		{"another variable of its own", proto.ManagedLauncher{Name: "p", NoProxy: "gw.example.com", Env: "X_TEAM=1"}, true},
		{"its own proxy", proto.ManagedLauncher{Name: "p", Proxy: "http://proxy.example:3128", NoProxy: "gw.example.com"}, false},
		{"a proxy in its environment", proto.ManagedLauncher{Name: "p", NoProxy: "gw.example.com", Env: "https_proxy=http://proxy.example:3128"}, false},
		{"the list in its environment", proto.ManagedLauncher{Name: "p", NoProxy: "gw.example.com", Env: "export NO_PROXY=other.example"}, false},
		{"no proxy at all", proto.ManagedLauncher{Name: "p", NoProxy: "*"}, false},
		{"no list", proto.ManagedLauncher{Name: "p", Kind: "api"}, false},
	} {
		if got := claudeprofile.MergesNoProxy(tc.l); got != tc.want {
			t.Errorf("%s: %v", tc.name, got)
		}
	}
	// `personad launch` is told to merge, with the user's settings' lists, which come before the shell's.
	home := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, "profile"))
	writeFile(t, filepath.Join(home, "profile", "settings.json"), `{"env":{"NO_PROXY":".corp.example","HTTPS_PROXY":"http://proxy.example:3128"}}`)
	n := &Node{home: home}
	n.setManaged([]proto.ManagedLauncher{follow, {Name: "o", Kind: "api", Proxy: "http://proxy.example:3128", NoProxy: "gw.example.com"}})
	if got, _ := n.launcherEnv("p")["no_proxy_merge"].(map[string]string); !maps.Equal(got, map[string]string{"NO_PROXY": ".corp.example"}) {
		t.Errorf("follow: %v", n.launcherEnv("p"))
	}
	if _, told := n.launcherEnv("o")["no_proxy_merge"]; told {
		t.Errorf("its own proxy: %v", n.launcherEnv("o"))
	}
}

// A provider that follows the computer's proxy adds its bypass list to each spelling the user's settings set (which
// Claude Code applies over the environment) and pins those; a spelling they leave alone is the launch environment's,
// with the shell's (#6238). Explicit proxies preserve both user bypasses and loopback.
func TestManagedSettingsPinTheBypassList(t *testing.T) {
	for _, key := range claudeprofile.ProxyEnvClear {
		t.Setenv(key, "")
	}
	home := t.TempDir()
	t.Setenv("CLAUDE_CONFIG_DIR", filepath.Join(home, "profile"))
	n := &Node{home: home, dir: filepath.Join(home, ".persona"), logger: log.New(io.Discard, "", 0)}
	n.setManaged([]proto.ManagedLauncher{
		{Name: "f", Kind: "api", BaseURL: "https://gw.example.com", Model: "m1", NoProxy: "gw.example.com"},
		{Name: "o", Kind: "api", BaseURL: "https://gw.example.com", Model: "m1", Proxy: "http://proxy.example:3128", NoProxy: "gw.example.com"},
		{Name: "d", Kind: "api", BaseURL: "https://gw.example.com", Model: "m1", NoProxy: "*"},
		{Name: "e", Kind: "api", BaseURL: "https://gw.example.com", Model: "m1", Proxy: "http://proxy.example:3128"},
	})
	pinned := func(name string) (upper, lower any) {
		env, _ := readSettings(t, n.claudeSettings(context.Background(), name, "", home))["env"].(map[string]any)
		return env["NO_PROXY"], env["no_proxy"]
	}
	settings := filepath.Join(home, "profile", "settings.json")
	for _, tc := range []struct {
		user, name   string
		upper, lower any
	}{
		{`{}`, "f", nil, nil},
		{`{"env":{"NO_PROXY":".corp.example"}}`, "f", "gw.example.com,.corp.example", nil},
		{`{"env":{"no_proxy":"localhost,.corp.example","NO_PROXY":"upper.example"}}`, "f", "gw.example.com,upper.example", "gw.example.com,localhost,.corp.example"},
		{`{"env":{"no_proxy":"localhost"}}`, "o", "gw.example.com,127.0.0.1,localhost,::1", "gw.example.com,127.0.0.1,localhost,::1"},
		{`{"env":{"no_proxy":"*"}}`, "e", "127.0.0.1,localhost,::1,*", "127.0.0.1,localhost,::1,*"},
		{`{"env":{"no_proxy":"localhost"}}`, "d", "*", "*"},
	} {
		writeFile(t, settings, tc.user)
		if up, low := pinned(tc.name); up != tc.upper || low != tc.lower {
			t.Errorf("%s with %s: %v %v", tc.name, tc.user, up, low)
		}
	}
}

func TestManagedSettingsKeepTheUsersProxyWhenItIsUnavailable(t *testing.T) {
	home := t.TempDir()
	profile := filepath.Join(home, "profile")
	writeFile(t, filepath.Join(profile, "settings.json"), `{"env":{"HTTPS_PROXY":"http://127.0.0.1:0"}}`)
	gateway := httptest.NewServer(http.NotFoundHandler())
	t.Cleanup(gateway.Close)
	n := &Node{home: home, dir: filepath.Join(home, ".persona"), logger: log.New(io.Discard, "", 0)}
	path, err := n.mergeManagedSettings("local", proto.ManagedLauncher{BaseURL: gateway.URL}, "", profile)
	if err != nil {
		t.Fatal(err)
	}
	env, _ := readSettings(t, path)["env"].(map[string]any)
	if value, overridden := env["HTTPS_PROXY"]; overridden {
		t.Fatalf("launcher settings override the user's proxy: %q", value)
	}
}
