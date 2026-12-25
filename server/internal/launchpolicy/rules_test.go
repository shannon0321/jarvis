package launchpolicy

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"
)

func at(s string) *time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return &t
}

func TestATemporaryDefaultHoldsUntilItExpires(t *testing.T) {
	t.Parallel()
	expires := at("2026-12-16T00:00:00Z")
	r := &Rules{Default: &Default{Tier: "fast", ExpiresAt: expires}}
	before, after := expires.Add(-time.Nanosecond), *expires
	pick, note, ok := r.Start(Pick{}, before)
	if !ok || pick != (Pick{Tier: "fast"}) || note != "launch policy: tier fast until 2026-12-16T00:00:00Z" {
		t.Fatalf("before expiry: %+v %q %v", pick, note, ok)
	}
	if pick, _, ok := r.Start(Pick{}, after); ok || pick != (Pick{}) || r.Active(after) != nil {
		t.Fatalf("at expiry the profile's default must come back: %+v %v", pick, ok)
	}
	forever := &Rules{Default: &Default{Model: "model-x"}}
	if pick, note, ok := forever.Start(Pick{}, after.Add(1000*time.Hour)); !ok || pick.Model != "model-x" || pick.Tier != "" || note != "launch policy: model model-x" {
		t.Fatalf("a default without expiry: %+v %q %v", pick, note, ok)
	}
	var none *Rules
	if _, _, ok := none.Start(Pick{}, before); ok || none.Active(before) != nil {
		t.Fatal("no policy names no default")
	}
	scopesOnly := &Rules{Machines: map[string]Scope{"box": {DenyTags: []string{"readonly"}}}}
	if _, _, ok := scopesOnly.Start(Pick{}, before); ok {
		t.Fatal("a policy with scopes only names no default")
	}
}

func TestTheCallersOwnPickWinsOverTheDefault(t *testing.T) {
	t.Parallel()
	r := &Rules{Default: &Default{Tier: "fast"}}
	now := time.Unix(1_000, 0)
	for _, caller := range []Pick{{Launcher: "codex"}, {Model: "model-y"}, {Tier: "deep"}, {Launcher: "claude", Model: "m", Tier: "t"}} {
		if pick, note, ok := r.Start(caller, now); ok || pick != caller || note != "" {
			t.Errorf("caller %+v was overridden: %+v %q", caller, pick, note)
		}
	}
}

func refusal(t *testing.T, err error) (key, text string) {
	t.Helper()
	var m *i18n.Message
	if !errors.As(err, &m) {
		t.Fatalf("not a catalog message: %v", err)
	}
	return m.Key, m.Text(i18n.En)
}

func TestAComputerScopeRefusesWorkOutsideIt(t *testing.T) {
	t.Parallel()
	r := &Rules{Machines: map[string]Scope{
		"box": {AllowCwd: []string{"~/work", "/srv/shared"}, DenyCwd: []string{"~/work/private"}, DenyTags: []string{"repo:example/secret"}},
		"ci":  {AllowTags: []string{"readonly", "project:docs"}},
		"win": {AllowCwd: []string{`C:\work`}},
	}}
	writable := TaskTags("worker", false, "", "")
	cases := []struct {
		name, machine, home, cwd string
		tags                     []string
		key                      string // "" admitted
	}{
		{"under an allowed directory", "box", "/home/me", "/home/me/work/app", writable, ""},
		{"an allowed directory itself", "box", "/home/me", "/srv/shared", writable, ""},
		{"under ~ as the computer's home", "box", "/home/me", "~/work/app", writable, ""},
		{"a sibling with the same prefix", "box", "/home/me", "/home/me/workshop", writable, "launchpolicy.cwd_outside"},
		{"outside every allowed directory", "box", "/home/me", "/tmp/app", writable, "launchpolicy.cwd_outside"},
		{"climbing out with ..", "box", "/home/me", "/home/me/work/../other", writable, "launchpolicy.cwd_outside"},
		{"a denied directory inside an allowed one", "box", "/home/me", "/home/me/work/private/x", writable, "launchpolicy.cwd_denied"},
		{"a denial regardless of case", "box", "/home/me", "/home/me/work/Private", writable, "launchpolicy.cwd_denied"},
		{"no directory at all", "box", "/home/me", "", writable, "launchpolicy.cwd_required"},
		{"a relative directory", "box", "/home/me", "work/app", writable, "launchpolicy.cwd_required"},
		{"an unknown home denies under ~", "box", "", "/srv/shared/x", writable, "launchpolicy.cwd_denied"},
		{"a denied tag", "box", "/home/me", "/srv/shared", TaskTags("worker", false, "", "Example/Secret"), "launchpolicy.tag_denied"},
		{"an allowed tag", "ci", "", "/anywhere", TaskTags("worker", true, "", ""), ""},
		{"another allowed tag", "ci", "", "", TaskTags("leader", false, "docs", ""), ""},
		{"no allowed tag", "ci", "", "/anywhere", writable, "launchpolicy.tag_required"},
		{"windows paths regardless of case", "win", "", `c:\Work\app`, writable, ""},
		{"windows outside", "win", "", `D:\work`, writable, "launchpolicy.cwd_outside"},
		{"a computer without scope", "other", "", "/anything", writable, ""},
	}
	for _, c := range cases {
		err := r.Admit(Dispatch{Machine: c.machine, Home: c.home, Cwd: c.cwd, Tags: c.tags})
		if c.key == "" {
			if err != nil {
				t.Errorf("%s: refused: %v", c.name, err)
			}
			continue
		}
		if err == nil {
			t.Errorf("%s: admitted", c.name)
			continue
		}
		key, text := refusal(t, err)
		if key != c.key || !strings.Contains(text, c.machine) || strings.Contains(text, "{") {
			t.Errorf("%s: %s %q, want %s naming the computer", c.name, key, text, c.key)
		}
	}
	var none *Rules
	if err := none.Admit(Dispatch{Machine: "box", Cwd: "/tmp"}); err != nil {
		t.Fatalf("no policy refused: %v", err)
	}
	_, text := refusal(t, r.Admit(Dispatch{Machine: "box", Home: "/home/me", Cwd: "/tmp/app", Tags: writable}))
	if !strings.Contains(text, "/tmp/app") || !strings.Contains(text, "~/work, /srv/shared") {
		t.Fatalf("the reason does not say what is allowed: %q", text)
	}
}

func TestTaskTagsDescribeTheKindOfWork(t *testing.T) {
	t.Parallel()
	if got := strings.Join(TaskTags("leader", true, "docs", "example/app"), " "); got != "role:leader readonly project:docs repo:example/app" {
		t.Fatal(got)
	}
	if got := strings.Join(TaskTags("worker", false, "", ""), " "); got != "role:worker writable" {
		t.Fatal(got)
	}
}

func TestOnlyAWellFormedPolicyIsStored(t *testing.T) {
	t.Parallel()
	now := time.Unix(1_000_000, 0)
	future := now.Add(time.Hour)
	past := now.Add(-time.Second)
	good := []*Rules{
		nil, {}, {Default: &Default{Tier: "fast", ExpiresAt: &future}}, {Default: &Default{Model: "model-x"}},
		{Machines: map[string]Scope{"box": {AllowCwd: []string{"/work", "~", "~/code", `C:\code`}, AllowTags: []string{"role:worker"}}}},
	}
	for _, r := range good {
		if err := r.Validate(now); err != nil {
			t.Errorf("%+v refused: %v", r, err)
		}
	}
	many := map[string]Scope{}
	for i := range maxMachines + 1 {
		many[strings.Repeat("m", i+1)] = Scope{DenyTags: []string{"x"}}
	}
	bad := map[string]*Rules{
		"empty default":       {Default: &Default{}},
		"tier and model":      {Default: &Default{Tier: "a", Model: "b"}},
		"padded tier":         {Default: &Default{Tier: " fast"}},
		"bad model":           {Default: &Default{Model: "-bad model"}},
		"expired":             {Default: &Default{Tier: "fast", ExpiresAt: &past}},
		"expires now":         {Default: &Default{Tier: "fast", ExpiresAt: &now}},
		"empty scope":         {Machines: map[string]Scope{"box": {}}},
		"relative directory":  {Machines: map[string]Scope{"box": {AllowCwd: []string{"code"}}}},
		"empty directory":     {Machines: map[string]Scope{"box": {DenyCwd: []string{""}}}},
		"tag with a space":    {Machines: map[string]Scope{"box": {AllowTags: []string{"role: worker"}}}},
		"empty computer id":   {Machines: map[string]Scope{"": {DenyTags: []string{"x"}}}},
		"too many computers":  {Machines: many},
		"too many tags":       {Machines: map[string]Scope{"box": {DenyTags: strings.Fields(strings.Repeat("t ", maxEntries+1))}}},
		"control in a prefix": {Machines: map[string]Scope{"box": {DenyCwd: []string{"/work\x00"}}}},
	}
	for name, r := range bad {
		if err := r.Validate(now); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestAPolicyIsReadStrictlyAndMergedByPresence(t *testing.T) {
	t.Parallel()
	var r Rules
	raw := `{"default":{"tier":"fast","expires_at":"2026-12-16T00:00:00+08:00"},"machines":{"box":{"allow_cwd":["/work"],"deny_tags":["repo:x"]}}}`
	if err := json.Unmarshal([]byte(raw), &r); err != nil {
		t.Fatal(err)
	}
	if r.Default.ExpiresAt.UTC().Format(time.RFC3339) != "2026-12-15T16:00:00Z" || r.Machines["box"].AllowCwd[0] != "/work" {
		t.Fatalf("decoded %+v", r)
	}
	for _, typo := range []string{`{"defualt":{}}`, `{"machines":{"box":{"alow_cwd":["/work"]}}}`, `{"default":{"tier":"x","expires":"soon"}}`} {
		var bad Rules
		if err := json.Unmarshal([]byte(typo), &bad); err == nil {
			t.Errorf("%s: a misspelt field was accepted", typo)
		}
	}
	old := &Rules{Default: &Default{Tier: "old"}}
	if got := (*Rules)(nil).Merge(old); got != old {
		t.Fatal("an absent policy must keep the stored one")
	}
	if got := (&Rules{}).Merge(old); got != nil {
		t.Fatal("an empty policy must clear the stored one")
	}
	if got := r.Merge(old); got != &r {
		t.Fatal("a policy must replace the stored one")
	}
}

func TestLauncherRulesAndWorkspaceHintValidationAndAdmit(t *testing.T) {
	t.Parallel()
	now := time.Unix(1_000_000, 0)
	r := &Rules{Machines: map[string]Scope{
		"box": {
			AllowLaunchers: []string{"codex", "claude"},
			DenyLaunchers:  []string{"cursor"},
			WorkspaceHint:  "use isolated worktrees under ~/code",
		},
	}}
	if err := r.Validate(now); err != nil {
		t.Fatalf("valid launcher/hint scope refused: %v", err)
	}
	if err := r.Admit(Dispatch{Machine: "box", Launcher: "codex"}); err != nil {
		t.Fatalf("allowed launcher refused: %v", err)
	}
	if err := r.Admit(Dispatch{Machine: "box", Launcher: "Claude"}); err != nil {
		t.Fatalf("allowed launcher (case-insensitive) refused: %v", err)
	}
	if key, _ := refusal(t, r.Admit(Dispatch{Machine: "box", Launcher: "cursor"})); key != "launchpolicy.launcher_denied" {
		t.Fatalf("denied launcher key = %q", key)
	}
	if key, _ := refusal(t, r.Admit(Dispatch{Machine: "box", Launcher: "pi"})); key != "launchpolicy.launcher_required" {
		t.Fatalf("unlisted launcher key = %q", key)
	}
	for name, bad := range map[string]*Rules{
		"launcher with space": {Machines: map[string]Scope{"box": {AllowLaunchers: []string{"bad name"}}}},
		"padded hint":         {Machines: map[string]Scope{"box": {WorkspaceHint: " padded "}}},
		"control in hint":     {Machines: map[string]Scope{"box": {WorkspaceHint: "line1\nline2"}}},
		"hint too long":       {Machines: map[string]Scope{"box": {WorkspaceHint: strings.Repeat("a", maxHintRunes+1)}}},
	} {
		if err := bad.Validate(now); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestMachinePolicyRedactsPrivateHomePaths(t *testing.T) {
	t.Parallel()
	r := &Rules{
		Default: &Default{Tier: "fast"},
		Machines: map[string]Scope{
			"linux": {
				AllowLaunchers: []string{"codex"},
				DenyLaunchers:  []string{"cursor"},
				AllowCwd:       []string{"/home/alice/projects", "/srv/shared"},
				DenyCwd:        []string{"/home/alice/secrets"},
				WorkspaceHint:  "stay under /home/alice/projects",
			},
			"mac": {
				AllowCwd: []string{"/Users/bob/work"},
			},
			"win": {
				AllowCwd: []string{`C:\Users\carol\repos`},
			},
		},
	}
	mp := r.MachinePolicy("linux", "/home/alice", true)
	if mp == nil || mp.Trust != "work" {
		t.Fatalf("linux policy = %+v", mp)
	}
	if mp.AllowCwd[0] != "~/projects" || mp.AllowCwd[1] != "/srv/shared" || mp.DenyCwd[0] != "~/secrets" {
		t.Fatalf("paths not redacted: %+v", mp)
	}
	if strings.Contains(mp.WorkspaceHint, "alice") || !strings.Contains(mp.WorkspaceHint, "~/projects") {
		t.Fatalf("hint leaked home path: %q", mp.WorkspaceHint)
	}
	if sum := mp.CompactSummary(); strings.Contains(sum, "alice") || !strings.Contains(sum, "allow_launchers=codex") || !strings.Contains(sum, "trust=work") {
		t.Fatalf("compact summary = %q", sum)
	}
	if mac := r.MachinePolicy("mac", "", false); mac == nil || mac.AllowCwd[0] != "~/work" {
		t.Fatalf("mac generic home redaction failed: %+v", mac)
	}
	if win := r.MachinePolicy("win", "", false); win == nil || win.AllowCwd[0] != "~/repos" {
		t.Fatalf("windows generic home redaction failed: %+v", win)
	}
	if none := r.MachinePolicy("plain", "/home/alice", false); none != nil {
		t.Fatalf("unconfigured non-work machine should return nil policy: %+v", none)
	}
	rec := r.RecoveryRuleText(time.Now(), map[string]string{"linux": "/home/alice"})
	if strings.Contains(rec, "alice") || strings.Contains(rec, "bob") || strings.Contains(rec, "carol") ||
		!strings.Contains(rec, "default=tier fast") || !strings.Contains(rec, "allow_launchers=codex") {
		t.Fatalf("recovery text = %q", rec)
	}
}
