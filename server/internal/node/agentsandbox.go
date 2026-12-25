package node

import (
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	codexprofile "github.com/shannon0321/jarvis/server/internal/node/harness/codex/profile"

	"github.com/shannon0321/jarvis/server/internal/extension/sandbox"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/shellcmd"
)

// The agent sandbox at Persona's own agent starts (#5357): the assistant's Claude on the CLI
// (started by the node), a managed launcher (`personad launch`, run by a pane's shell) and a Codex started from the
// phone (`personad codex-start`, the same). Off unless turned on; on, a start whose agent has a sandbox of its own that
// would clash, or whose sandbox cannot be told, is not wrapped and says why. A start that cannot be wrapped runs as
// before.

// agentSandboxEnv turns the agent sandbox on or off for the process that reads it, over the switch file.
const agentSandboxEnv = "PERSONA_AGENT_SANDBOX"

// agentSandboxStatusFile keeps the last status of each kind of start, for the doctor.
const agentSandboxStatusFile = "agent-sandbox-status.json"

// agentSandboxProbe and agentSandboxCheck are what the sandbox package uses to find out what this machine can do
// (tests replace them).
var (
	agentSandboxProbe = sandbox.AgentProbe
	agentSandboxCheck func(profile string) error // nil: sandbox-exec tries the profile
)

// agentSandboxOn says whether the agent sandbox is on for this process and why: PERSONA_AGENT_SANDBOX (on / off, of
// this process: launchd's for the node, the pane's shell for `personad launch` and codex-start), else the switch file
// in the data directory (the same for every process on the machine).
func agentSandboxOn(dir string) (bool, string) {
	if v, ok := identity.LookupEnv(agentSandboxEnv); ok {
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "1", "on", "true", "yes":
			return true, agentSandboxEnv + "=" + v
		case "0", "off", "false", "no":
			return false, agentSandboxEnv + "=" + v
		}
	}
	if _, err := os.Stat(filepath.Join(dir, sandbox.AgentOnFile)); err == nil {
		return true, filepath.Join(dir, sandbox.AgentOnFile)
	}
	return false, ""
}

// agentDataDirs includes the node's root, the configured root and the canonical default, each once.
// The sandbox package resolves existing custom symlinks to real paths; it creates no directory aliases.
func agentDataDirs(home, dir string) []string {
	var dirs []string
	for _, path := range []string{dir, identity.DataDir(home), filepath.Join(home, ".persona")} {
		if !slices.Contains(dirs, path) {
			dirs = append(dirs, path)
		}
	}
	return dirs
}

// wrapAgent is sandbox.WrapAgent for one start (where: what started it, for the log and the doctor) when the switch is
// on; inner returns the structured reason the agent's own sandbox would clash (nil when none), asked only then. A
// start that is not wrapped is logged with its canonical default-language why.
func wrapAgent(where, home, dir, cwd string, settings []string, inner func() *sandbox.StatusReason, argv, env []string, logf func(string, ...any)) ([]string, []string, sandbox.AgentStatus) {
	on, _ := agentSandboxOn(dir)
	if !on {
		return argv, env, sandbox.AgentStatus{State: sandbox.AgentOff}
	}
	plan := sandbox.AgentPlan{DataDirs: agentDataDirs(home, dir), Home: home, Cwd: cwd, LauncherSettings: settings,
		Probe: agentSandboxProbe, Check: agentSandboxCheck}
	if shellcmd.EnvValue(env, sandbox.AgentEnv) != "1" && inner != nil {
		plan.InnerReason = inner()
	}
	argv, env, st := sandbox.WrapAgent(plan, argv, env)
	if st.State != sandbox.AgentActive && logf != nil {
		logf("agent sandbox: %s not wrapped (%s): %s", where, st.State, st.Why)
	}
	recordAgentSandbox(dir, where, st)
	return argv, env, st
}

// paneStartWhere is the doctor's name for an agent the node starts in a herdr or Orca pane by a launcher other than
// `personad launch`.
const paneStartWhere = "pane"

// notePaneStart records, while the sandbox is on, that an agent the node starts in a pane with launcher runs outside
// it: there only a managed launcher (`personad launch`, which records its own start and clears this one) is wrapped, and herdr's resume
// repeats the same command. The doctor then warns
// instead of reading as if every agent were covered.
func (n *Node) notePaneStart(launcher string) {
	if _, managed := n.managedLauncher(launcher); managed {
		// Once pane starts go through a managed launcher, an earlier unwrapped one is no longer what the doctor warns of.
		forgetAgentSandbox(n.dir, paneStartWhere)
		return
	}
	if on, _ := agentSandboxOn(n.dir); !on {
		return
	}
	reason := sandbox.NewStatusReason("node-doctor.sandbox_pane_start", i18n.Args{"launcher": launcher})
	st := sandbox.AgentStatus{State: sandbox.AgentSkipped, Why: reason.Error(), Reason: reason}
	log.Printf("agent sandbox: %s not wrapped (%s): %s", paneStartWhere, st.State, st.Why)
	recordAgentSandbox(n.dir, paneStartWhere, st)
}

// agentSandboxRecord is one kind of start's last status.
type agentSandboxRecord struct {
	At time.Time `json:"at"`
	sandbox.AgentStatus
}

// recordAgentSandbox keeps st as where's last status (best effort: two starts at once may lose one).
func recordAgentSandbox(dir, where string, st sandbox.AgentStatus) {
	all := readAgentSandboxStatus(dir)
	all[where] = agentSandboxRecord{At: time.Now().UTC(), AgentStatus: st}
	writeAgentSandboxStatus(dir, all)
}

// forgetAgentSandbox drops where's last status, when there is one.
func forgetAgentSandbox(dir, where string) {
	all := readAgentSandboxStatus(dir)
	if _, ok := all[where]; !ok {
		return
	}
	delete(all, where)
	writeAgentSandboxStatus(dir, all)
}

func writeAgentSandboxStatus(dir string, all map[string]agentSandboxRecord) {
	path := filepath.Join(dir, agentSandboxStatusFile)
	b, err := json.MarshalIndent(all, "", "  ")
	if err != nil {
		return
	}
	tmp, err := os.CreateTemp(dir, "."+agentSandboxStatusFile+"-*")
	if err != nil {
		return
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return
	}
	if tmp.Close() == nil {
		_ = os.Rename(tmp.Name(), path)
	}
}

func readAgentSandboxStatus(dir string) map[string]agentSandboxRecord {
	all := map[string]agentSandboxRecord{}
	if b, err := os.ReadFile(filepath.Join(dir, agentSandboxStatusFile)); err == nil {
		_ = json.Unmarshal(b, &all)
	}
	if all == nil {
		all = map[string]agentSandboxRecord{}
	}
	return all
}

// settingsArgs are the files a command line passes with --settings (inline JSON left out).
func settingsArgs(argv []string) []string {
	var out []string
	for i, a := range argv {
		v, ok := "", false
		if a == "--settings" && i+1 < len(argv) {
			v, ok = argv[i+1], true
		} else if s, cut := strings.CutPrefix(a, "--settings="); cut {
			v, ok = s, true
		}
		if ok && !strings.HasPrefix(strings.TrimSpace(v), "{") {
			out = append(out, v)
		}
	}
	return out
}

// claudeManagedSettings are where an administrator's settings for Claude Code live on macOS.
var claudeManagedSettings = []string{"/Library/Application Support/ClaudeCode/managed-settings.json"}

// claudeManagedSettingsDirs hold more of them, one file each.
var claudeManagedSettingsDirs = []string{"/Library/Application Support/ClaudeCode/managed-settings.d"}

func claudeInnerReason(argv, env []string, cwd, home string, dirs []string) *sandbox.StatusReason {
	cfg := shellcmd.EnvValue(env, "CLAUDE_CONFIG_DIR")
	if cfg == "" {
		cfg = filepath.Join(home, ".claude")
	}
	var files []string
	for _, d := range append([]string{cfg}, dirs...) {
		if f := filepath.Join(proto.ExpandHome(d, home), "settings.json"); !slices.Contains(files, f) {
			files = append(files, f)
		}
	}
	if cwd != "" {
		for d := filepath.Clean(cwd); ; d = filepath.Dir(d) {
			files = append(files, filepath.Join(d, ".claude", "settings.json"), filepath.Join(d, ".claude", "settings.local.json"))
			if d == "/" || d == filepath.Dir(d) {
				break
			}
		}
	}
	files = append(files, claudeManagedSettings...)
	for _, d := range claudeManagedSettingsDirs {
		if ents, err := os.ReadDir(d); err == nil {
			for _, e := range ents {
				if strings.HasSuffix(e.Name(), ".json") {
					files = append(files, filepath.Join(d, e.Name()))
				}
			}
		}
	}
	for _, f := range files {
		b, err := os.ReadFile(f)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return sandbox.NewStatusReason("node-doctor.sandbox_claude_settings_unreadable", i18n.Args{"path": f})
		}
		if reason := claudeSandboxInReason(b, f); reason != nil {
			return reason
		}
	}
	for i, a := range argv {
		var v string
		if a == "--settings" && i+1 < len(argv) {
			v = argv[i+1]
		} else if s, ok := strings.CutPrefix(a, "--settings="); ok {
			v = s
		} else {
			continue
		}
		if t := strings.TrimSpace(v); strings.HasPrefix(t, "{") {
			if reason := claudeSandboxInReason([]byte(t), "--settings"); reason != nil {
				return reason
			}
			continue
		}
		b, err := os.ReadFile(proto.ExpandHome(v, home))
		if err != nil {
			return sandbox.NewStatusReason("node-doctor.sandbox_claude_inline_settings_unreadable", i18n.Args{"path": v})
		}
		if reason := claudeSandboxInReason(b, v); reason != nil {
			return reason
		}
	}
	return nil
}

func claudeSandboxInReason(b []byte, where string) *sandbox.StatusReason {
	var s map[string]json.RawMessage
	if err := json.Unmarshal(b, &s); err != nil {
		return sandbox.NewStatusReason("node-doctor.sandbox_claude_settings_invalid_json", i18n.Args{"where": where})
	}
	raw, ok := s["sandbox"]
	if !ok || string(raw) == "null" || string(raw) == "false" {
		return nil
	}
	var sb struct {
		Enabled *bool `json:"enabled"`
	}
	if json.Unmarshal(raw, &sb) != nil {
		return sandbox.NewStatusReason("node-doctor.sandbox_claude_settings_invalid_sandbox", i18n.Args{"where": where})
	}
	if sb.Enabled != nil && !*sb.Enabled {
		return nil
	}
	if sb.Enabled == nil {
		return nil // a sandbox block that does not turn it on (only its options)
	}
	return sandbox.NewStatusReason("node-doctor.sandbox_claude_own", i18n.Args{"where": where})
}

// codexManagedConfig are an administrator's Codex settings: they can force a sandbox mode over the user's.
var codexManagedConfig = []string{"/etc/codex/managed_config.toml", "/etc/codex/requirements.toml"}

func codexInnerReason(argv, env []string, cwd, home string) *sandbox.StatusReason {
	return codexprofile.InnerSandboxReason(argv, env, cwd, home, codexManagedConfig)
}
