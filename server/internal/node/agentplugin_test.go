package node

import (
	"cmp"
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/claudeplugin"
	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Tests start claude without the plugin unless one says which claude it is: asking a real one would make what they
// expect depend on the machine.
func init() { claudeVersionProbe = func(context.Context) (string, bool) { return "", false } }

func TestVersionAtLeast(t *testing.T) {
	for v, want := range map[string]bool{"2.1.0": true, "2.1.318": true, "2.2.0-beta": true, "3.0.0": true, "2.0.99": false, "1.9.9": false,
		"": false, "2.1": false, "x.1.0": false} {
		if got := claudeplugin.VersionAtLeast(v, pluginMinVersion); got != want {
			t.Errorf("%q: %v", v, got)
		}
	}
}

// The agents Persona starts load its plugin for their session (--plugin-dir), with a claude that takes it; with an
// older one, or one whose version is not known, they start as before. The plugin is written when the node starts.
func TestAgentPlugin(t *testing.T) {
	useShellLauncherNames(t)
	for _, tc := range []struct {
		version string
		flag    bool
	}{{"2.1.318", true}, {"2.0.9", false}, {"", false}} {
		claudeVersionProbe = func(context.Context) (string, bool) { return tc.version, false }
		n, f, home := herdrNode(t)
		if err := n.writeClaudeConfig(); err != nil {
			t.Fatal(err)
		}
		plugin := filepath.Join(personaDir(home), "agent-plugin")
		if st, err := os.Stat(filepath.Join(plugin, "skills", "persona-office", "scripts", "office.sh")); err != nil || st.Mode()&0o111 == 0 {
			t.Fatalf("the plugin's script: %v", err)
		}
		if _, err := os.Stat(filepath.Join(plugin, ".claude-plugin", "plugin.json")); err != nil {
			t.Fatal(err)
		}
		cwd := mkdir(t, filepath.Join(home, "proj"))
		writeFile(t, filepath.Join(cwd, "AGENTS.md"), "rules\n") // no folder is added for it: a terminal's Claude would stop to ask about one
		f.reply("workspace.list", map[string]any{"workspaces": []any{map[string]any{"workspace_id": "w1", "label": "proj"}}})
		startHerdr(f, "w1:p2", proto.StatusIdle)
		f.reply("tab.create", map[string]any{"tab": map[string]any{"tab_id": "w1:t2"}, "root_pane": map[string]any{"pane_id": "w1:p2"}})
		f.screenSteps("w1:p2", isKeys(), screenFixture(t, "claude-2.1.312-empty-162.txt"))
		if _, err := request(t, n, "session.start", map[string]any{"session_id": startID, "cwd": cwd, "async": true}); err != nil {
			t.Fatal(err)
		}
		waitCalls(t, f, "pane.send_input", 1)
		want := startCmd("claude", "--session-id "+startID, personaDir(home))
		if tc.flag { // the hooks go in a plugin too, and Persona passes no --settings (hooksplugin.go)
			want = inAgentEnv(personaDir(home), "HERDR_AGENT=claude claude --session-id "+startID+" --mcp-config "+shellQuote(filepath.Join(personaDir(home), "mcp.json"))+
				" --allowedTools "+shellQuote(pluginToolsRule(personaDir(home)))+
				" --plugin-dir "+shellQuote(plugin)+
				" --plugin-dir "+shellQuote(filepath.Join(personaDir(home), "claude-hooks")), shellQuote)
		}
		if typed := f.trace("pane.send_input"); !slices.Contains(typed, call("pane.send_input", map[string]any{"pane_id": "w1:p2", "keys": []string{"Enter"}, "text": want})) {
			t.Errorf("claude %q: typed %v, want %s", tc.version, typed, want)
		}
	}
	claudeVersionProbe = func(context.Context) (string, bool) { return "", false }
}

// Once known, Claude's version holds over a node's restart and over unanswered questions, updates on a new version, and
// clears both memory and disk when Claude is no longer installed.
func TestClaudeVersionOutlastsASlowQuestion(t *testing.T) {
	file := filepath.Join(t.TempDir(), "claude-version")
	withClaudeVersion(t, "2.1.358")
	if v := (&claudeVersionCache{file: file}).get(t.Context()); v != "2.1.358" {
		t.Fatalf("first asked: %q", v)
	}
	type reply struct {
		v       string
		missing bool
	}
	restarted, asked, answer := &claudeVersionCache{file: file}, make(chan struct{}, 2), make(chan reply)
	claudeVersionProbe = func(context.Context) (string, bool) { asked <- struct{}{}; r := <-answer; return r.v, r.missing }
	if v := restarted.peek(); v != "2.1.358" {
		t.Errorf("after a restart: %q", v)
	}
	for _, r := range []reply{{v: "", missing: false}, {v: "2.1.360", missing: false}} {
		for range 2 { // the question is out: neither start waits for it, and it is asked once
			if v := restarted.get(t.Context()); v != "2.1.358" {
				t.Errorf("while asked again: %q", v)
			}
		}
		<-asked
		answer <- r
		waitFor(t, "the answer", func() bool { restarted.mu.Lock(); defer restarted.mu.Unlock(); return restarted.done == nil })
		if v, want := restarted.get(t.Context()), cmp.Or(r.v, "2.1.358"); v != want {
			t.Errorf("answered %+v: %q, want %q", r, v, want)
		}
		restarted.mu.Lock()
		restarted.at = time.Now().Add(-claudeVersionFor - time.Second)
		restarted.mu.Unlock()
	}
	if len(asked) != 0 {
		t.Error("asked more than once at a time")
	}
	if b, err := os.ReadFile(file); err != nil || string(b) != "2.1.360" {
		t.Errorf("kept %q, %v", b, err)
	}
	// When Claude is uninstalled (missing=true), both cached version and persisted file are cleared.
	if v := restarted.get(t.Context()); v != "2.1.360" {
		t.Errorf("before uninstall answer: %q", v)
	}
	<-asked
	answer <- reply{v: "", missing: true}
	waitFor(t, "uninstall answer", func() bool { restarted.mu.Lock(); defer restarted.mu.Unlock(); return restarted.done == nil })
	if v := restarted.peek(); v != "" {
		t.Errorf("after missing: %q, want empty", v)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("claude-version file still exists after missing: %v", err)
	}
}

// A cold start caps its wait while the first question finishes in the background (without a second wait in the same
// launch, never holding the lock across the shell probe), ignores corrupted disk content, and does not let a slow empty
// answer erase a version reported in the meantime.
func TestClaudeVersionColdStartDoesNotBlockLockOrRunner(t *testing.T) {
	prevWait := claudeVersionWait
	claudeVersionWait = 20 * time.Millisecond
	t.Cleanup(func() { claudeVersionWait = prevWait })

	file := filepath.Join(t.TempDir(), "claude-version")
	if err := os.WriteFile(file, []byte("not-a-version\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	asked, answer := make(chan struct{}, 2), make(chan string)
	withClaudeVersion(t, "")
	claudeVersionProbe = func(context.Context) (string, bool) { asked <- struct{}{}; return <-answer, false }

	cold := &claudeVersionCache{file: file}
	got := make(chan string, 1)
	go func() { got <- cold.get(t.Context()) }()
	<-asked
	// While the cold probe is running, peek must not block and corrupted disk text yields "".
	if v := cold.peek(); v != "" {
		t.Errorf("peek during cold probe: %q", v)
	}
	// The cold start returns after claudeVersionWait without waiting forever.
	if v := <-got; v != "" {
		t.Errorf("cold wait expired: %q", v)
	}
	// A second get() in the same cold window returns immediately without waiting another claudeVersionWait.
	cold.mu.Lock()
	cold.started = time.Now().Add(-2 * time.Second)
	cold.mu.Unlock()
	claudeVersionWait = time.Second
	t0 := time.Now()
	if v := cold.get(t.Context()); v != "" {
		t.Errorf("second cold get: %q", v)
	}
	if time.Since(t0) >= 500*time.Millisecond {
		t.Errorf("second cold get waited %v, expected immediate return", time.Since(t0))
	}
	claudeVersionWait = 20 * time.Millisecond
	// Once the background probe finishes, the version is kept in memory and overwrites the bad file.
	answer <- "2.1.358"
	waitFor(t, "cold probe to finish", func() bool { cold.mu.Lock(); defer cold.mu.Unlock(); return cold.done == nil })
	if v := cold.get(t.Context()); v != "2.1.358" {
		t.Errorf("after background answer: %q", v)
	}
	if b, err := os.ReadFile(file); err != nil || string(b) != "2.1.358" {
		t.Errorf("kept %q, %v", b, err)
	}

	// A set() arriving during an in-flight cold probe is never blocked or clobbered by an empty probe result.
	cold2 := &claudeVersionCache{file: filepath.Join(t.TempDir(), "claude-version-2")}
	go func() { got <- cold2.get(t.Context()) }()
	<-asked
	if v := cold2.set("2.1.359"); v != "2.1.359" {
		t.Errorf("set during cold probe: %q", v)
	}
	answer <- ""
	waitFor(t, "cold2 probe to finish", func() bool { cold2.mu.Lock(); defer cold2.mu.Unlock(); return cold2.done == nil })
	<-got
	if v := cold2.peek(); v != "2.1.359" {
		t.Errorf("empty answer overwrote set version: %q", v)
	}
}

// The assistant is allowed Persona's tools and its own copy of the office skill's script, at its exact path.
func TestAssistantAllowsTheOfficeScript(t *testing.T) {
	n, home := testNode(t)
	want := assistantAllowedTools + ",mcp__" + compat.MCPServer + ",Bash(sh " + filepath.Join(identity.AssistantDir(home), ".claude", "skills", "persona-office", "scripts", "office.sh") + " *)"
	if got := n.assistantTools(true); got != want {
		t.Fatalf("%s\nwant %s", got, want)
	}
}

// An Agent Persona starts is allowed exactly its own Persona tools (assistantwire.AgentOwnTools, #4966), under both
// names the node's mcp.json registers, and nothing else of Persona's: not its whole server, the phone's tools, a
// connector's, dispatch or the assistant's own, which keep their card. Each is a tool the node names the calling
// Agent's session for (assistantwire.CallerTools). Nothing of it goes into the files every session shares or the machine's Claude
// settings: it is the start's own flag, so a session the user starts themselves is asked as before.
func TestAgentAllowsOnlyItsOwnPersonaTools(t *testing.T) {
	n, home := testNode(t)
	n.dir, n.bin = personaDir(home), "/usr/local/bin/personad"
	var want []string
	for _, tool := range []string{"report_to_supervisor", "task_review"} {
		want = append(want, "mcp__persona__"+tool)
	}
	got := strings.Split(n.agentAllowedTools(false), ",")
	if !slices.Equal(got, want) {
		t.Fatalf("allowed %q\nwant %q", got, want)
	}
	for _, name := range got {
		if base := name[strings.LastIndex(name, "__")+2:]; !slices.Contains(assistantwire.CallerTools, base) {
			t.Errorf("%s: not one of the tools that act for the Agent calling them (assistantwire.CallerTools)", name)
		}
	}
	for _, asked := range []string{"phone_notify", "phone_messages_compose", "phone_calendar_create_event",
		"mail_send", "mail_read", "agent_start", "agent_send", "task_plan", "notify_user", "persona_settings"} {
		for _, name := range compat.MCPToolNames([]string{asked}) {
			if slices.Contains(got, name) {
				t.Errorf("%s is allowed: it must keep its card", name)
			}
		}
	}
	for _, server := range []string{"mcp__persona", "mcp__" + compat.MCPServer} {
		if slices.Contains(got, server) {
			t.Errorf("Persona's whole server %s is allowed", server)
		}
	}
	if with := n.agentAllowedTools(true); with != strings.Join(want, ",")+","+officeRule(n.agentOfficeScript()) {
		t.Errorf("with the plugin: %s", with)
	}

	if err := writeGeneratedConfig(n.dir, n.bin); err != nil {
		t.Fatal(err)
	}
	var mcp struct {
		Servers map[string]json.RawMessage `json:"mcpServers"`
	}
	if b, err := os.ReadFile(filepath.Join(n.dir, "mcp.json")); err != nil || json.Unmarshal(b, &mcp) != nil {
		t.Fatalf("mcp.json: %v", err)
	}
	if len(mcp.Servers) != 1 || mcp.Servers["persona"] == nil {
		t.Fatalf("mcp.json registers %v: the allowed names must be the ones it registers, once", slices.Collect(maps.Keys(mcp.Servers)))
	}
	settings, err := os.ReadFile(filepath.Join(n.dir, "claude-settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(settings), `"permissions"`) || strings.Contains(string(settings), "report_to_supervisor") {
		t.Errorf("the shared settings allow tools: %s", settings)
	}
	if _, err := os.Stat(filepath.Join(home, ".claude", "settings.json")); !os.IsNotExist(err) {
		t.Errorf("the machine's Claude settings were written: %v", err)
	}
}

// The assistant's skills go to Claude as a plugin only where they are the assistant's and one, where claude loads it, and
// where no setting has a switch on one of them, which a plugin's would not take.
func TestAssistantSkillsPlugin(t *testing.T) {
	n, home := readingClaudeHome(t)
	if _, err := request(t, n, "assistant.prepare", map[string]any{"dir": ".persona/assistant", "rules_md": "rules\n"}); err != nil {
		t.Fatal(err)
	}
	cwd := identity.AssistantDir(home)
	settings := filepath.Join(cwd, ".claude", "settings.json")
	writeFile(t, filepath.Join(cwd, ".claude", "skills", "folder", "SKILL.md"), "---\nname: declared\nuser-invocable: false\n---\n")
	writeFile(t, filepath.Join(cwd, ".claude", "skills", "bare", "SKILL.md"), "No header.\n")
	for _, tc := range []struct {
		cwd, version, settings string
		given                  bool
	}{
		{cwd, "2.1.358", `{"skillOverrides":{"folder":"off"}}`, false},
		{cwd, "2.1.358", `{"skillOverrides":{"declared":"off"}}`, false},
		{cwd, "2.1.358", `{"skillOverrides":{"bare":"off"}}`, false},
		{cwd, "2.1.358", `{}`, true},
		{cwd, "2.1.358", `{"skillOverrides":{"persona-view":"on","another":"off"}}`, true},
		{cwd, "2.1.358", `{"skillOverrides":{"persona-view":"off"}}`, false},
		{cwd, "2.1.358", `{"skillOverrides":{"persona-view":"user-invocable-only"}}`, false},
		{cwd, "2.1.358", `{"skillOverrides":{"persona-view":"name-only"}}`, false},
		{cwd, "2.1.358", `{"permissions":{"deny":["Skill(persona-view)"]}}`, false},
		{cwd, "2.0.9", `{}`, false},
		{home, "2.1.358", `{}`, false},
	} {
		writeFile(t, settings, tc.settings)
		n.claudeV.set(tc.version)
		want := ""
		if tc.given {
			want = filepath.Join(cwd, ".claude", "skills")
		}
		if got := n.assistantSkillsPlugin(t.Context(), "claude", "", tc.cwd); got != want {
			t.Errorf("%s, claude %s, %s: %q, want %q", tc.cwd, tc.version, tc.settings, got, want)
		}
	}
	// A folder that cannot be made one: its skills stay what Claude Code finds by itself.
	writeFile(t, settings, `{}`)
	n.claudeV.set("2.1.358")
	manifest := filepath.Join(cwd, ".claude", "skills", ".claude-plugin")
	if err := os.RemoveAll(manifest); err != nil {
		t.Fatal(err)
	}
	writeFile(t, manifest, "a file")
	if got := n.assistantSkillsPlugin(t.Context(), "claude", "", cwd); got != "" {
		t.Errorf("a folder without the manifest is given as the plugin %s", got)
	}
}

func TestClaudeAgentPluginSkillsRespectWorkspaceAndUserScope(t *testing.T) {
	fakeClaudeManagedSettings(t)
	n, home := readingClaudeHome(t)
	cwd := mkdir(t, filepath.Join(home, "project"))
	shared := filepath.Join(home, "shared")
	t.Setenv("PERSONA_SKILLS_DIR", shared)
	personal := filepath.Join(home, ".claude", "skills")
	for _, entry := range []struct{ base, name string }{{personal, "design"}, {shared, "research"}, {personal, "hidden"}, {filepath.Join(cwd, ".claude", "skills"), "project-only"}} {
		writeFile(t, filepath.Join(entry.base, entry.name, "SKILL.md"), "---\nname: "+entry.name+"\n---\nCheck")
	}
	private := filepath.Join(identity.AssistantDir(home), ".agents", "skills", "private")
	writeFile(t, filepath.Join(private, "SKILL.md"), "---\nname: private\n---\nMain")
	if err := os.Symlink(private, filepath.Join(shared, "private")); err != nil {
		t.Fatal(err)
	}
	settings := filepath.Join(cwd, ".claude", "settings.json")
	writeFile(t, settings, `{"skillOverrides":{"hidden":"off"}}`)
	files := n.agentPluginSkills(t.Context(), "user-settings-only", cwd)
	if len(files) != 2 || files["design"] == "" || files["research"] == "" {
		t.Fatalf("wrong scope: %v", files)
	}
	writeFile(t, settings, `{"permissions":{"deny":["Skill"]}}`)
	if files := n.agentPluginSkills(t.Context(), "user-settings-only", cwd); len(files) > 0 {
		t.Fatalf("privileged plugin: %v", files)
	}
}

func TestClaudeAgentPluginIndirectWrapperAndPrivateHome(t *testing.T) {
	fakeClaudeManagedSettings(t)
	n, home := readingClaudeHome(t)
	cwd := mkdir(t, filepath.Join(home, "workspace"))
	shared := filepath.Join(home, "shared")
	t.Setenv("PERSONA_SKILLS_DIR", shared)
	writeFile(t, filepath.Join(shared, "shared-skill", "SKILL.md"), "---\nname: shared-skill\n---\nReview")
	launcher := "wrapped-agent"
	wrapper := filepath.Join(home, "bin", launcher)
	if err := os.WriteFile(wrapper, []byte("#!/bin/sh\nexec /example/managed-launcher run -- \"$@\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := scriptProbe(wrapper, nil); err != errProbeUnseen {
		t.Fatalf("fixture is not an indirect wrapper: %v", err)
	}
	if files := n.agentPluginSkills(t.Context(), launcher, cwd); len(files) != 1 || files["shared-skill"] == "" {
		t.Fatalf("indirect wrapper: %v", files)
	}
	private := filepath.Join(n.dir, "harness-homes", "isolated")
	if err := os.MkdirAll(filepath.Join(private, "projects"), 0700); err != nil {
		t.Fatal(err)
	}
	raw, _ := json.Marshal(map[string]any{launcher: map[string]any{"env": map[string]string{"CLAUDE_CONFIG_DIR": private}}})
	writeFile(t, filepath.Join(n.dir, "launcher-environment.json"), string(raw))
	if files := n.agentPluginSkills(t.Context(), launcher, cwd); len(files) != 0 {
		t.Fatalf("shared plugin entered private home: %v", files)
	}
	if dir, err := n.claudeSkillProfile(t.Context(), launcher, ""); err != nil || dir != private {
		t.Fatalf("wrong catalog home %q, %v", dir, err)
	}
}
