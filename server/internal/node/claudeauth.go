package node

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	claudeprofile "github.com/shannon0321/jarvis/server/internal/node/harness/claude/profile"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// claude.auth_status: whether Claude Code is signed in, as the launcher runs it, without a
// model request. `claude auth status --json` answers from what Claude Code finds where it runs: the credentials in its
// config directory, and a key or gateway token in its environment or --settings. So it runs exactly as a start does:
// the launcher's command in the login shell (launcherCommand: plain claude with the machine's claude_start_dir, a
// ~/.zshrc function, `personad launch <name>` for a managed one) with the --settings a start gives it (claudeSettings:
// a managed launcher's gateway over the user's global settings env). Run elsewhere it would say signed in for a key
// the launcher does not use, or signed out for a login it does.

// claudeAuthTimeout bounds one status run (an interactive zsh, then Claude Code reading its credentials, which may
// refresh a token).
var claudeAuthTimeout = 20 * time.Second

// claudeAuthStatus answers claude.auth_status for launcher name ("" is plain claude). Anything it cannot read is
// unknown with a reason, never an error: the readiness takes unknown as "not known", not as a problem.
func (n *Node) claudeAuthStatus(ctx context.Context, name string) (proto.ClaudeAuthStatus, error) {
	if name == "" {
		name = "claude"
	}
	return n.claudeAuthStatusIn(ctx, name, "")
}

// claudeAuthStatusProfile checks the exact profile a new conversation selected, not the machine's default login.
func (n *Node) claudeAuthStatusProfile(ctx context.Context, name, selected string) (proto.ClaudeAuthStatus, error) {
	return n.claudeAuthStatusIn(ctx, name, claudeprofile.ShellSetup(n.assistantConfigDir(name, selected), scriptPath))
}

func (n *Node) claudeAuthStatusIn(ctx context.Context, name, profile string) (proto.ClaudeAuthStatus, error) {
	if name == "" {
		name = "claude"
	}
	if err := n.runnableLauncher(ctx, name, false); err != nil {
		return proto.ClaudeAuthStatus{}, err // a word that is no launcher here would run as a command
	}
	unknown := func(reason string) proto.ClaudeAuthStatus {
		return proto.ClaudeAuthStatus{State: proto.ClaudeAuthUnknown, Reason: reason}
	}
	if m, managed := n.managedLauncher(name); managed {
		if m.AgentType() != "claude" {
			return unknown(proto.ClaudeAuthNotClaude), nil
		}
	} else if name != "claude" {
		if n.runtimes.launcherRuntime(name) != nil {
			return unknown(proto.ClaudeAuthNotClaude), nil
		}
		if d := n.launcherProbeCached(ctx, name); d.Agent != "" && d.Agent != "claude" {
			return unknown(proto.ClaudeAuthNotClaude), nil // Codex, a compatible CLI: they have no `claude auth`
		}
	}
	return claudeprofile.ProbeAuth(ctx, n.claudeV.get(ctx), claudeAuthTimeout, func(runCtx context.Context, dir, ours string) string {
		cmd, err := n.launcherCmd(runCtx, name, profile, "--settings", n.claudeSettings(ctx, name, ours, dir), "auth", "status", "--json")
		if err != nil {
			return ""
		}
		cmd.Dir = dir
		out, _ := cmd.CombinedOutput() // a signed-out launcher exits 1 with the same status object
		return string(out)
	}, parseClaudeAuthStatus)
}

// assistantNewProfileAuth refuses a new automatically selected private profile only when Claude Code explicitly says
// it is signed out. Explicit or launcher-owned profiles, managed providers and resumes keep their existing behavior.
// Unknown status (old Claude Code, an unreadable answer or a timeout) fails open; the turn retains its own error handling.
func (n *Node) assistantNewProfileAuth(ctx context.Context, launcher, asked, selected string) error {
	if asked != "" || n.sessionScope != nil {
		return nil
	}
	if _, managed := n.managedLauncher(launcher); managed {
		return nil
	}
	if n.assistantLauncherProfile(ctx, launcher) != "" ||
		!claudeprofile.SameSelection(selected, n.assistantConfigDir(launcher, "")) {
		return nil
	}
	st, err := n.claudeAuthStatusProfile(ctx, launcher, selected)
	if err != nil || st.State != proto.ClaudeNotLoggedIn {
		return nil
	}
	dir := n.assistantConfigDir(launcher, selected)
	message := "the new conversation's dedicated Claude Code profile is not signed in; on this computer run " +
		"CLAUDE_CONFIG_DIR=" + shellQuote(dir) + " " + launcher +
		` and sign in, or start a new conversation with config_dir "legacy" to reuse an existing login`
	data, _ := json.Marshal(map[string]any{"delivered": "none", "retryable": false, "launcher": launcher})
	return &rpc.Error{Code: proto.TurnErrorNotLoggedIn, Message: message, Data: data}
}

func parseClaudeAuthStatus(out string) (proto.ClaudeAuthStatus, bool) {
	return claudeprofile.ParseAuthStatus(terminalEscapes.ReplaceAllString(out, ""), keySourceName)
}

// keySourceName keeps a key's source only when it is a name (ANTHROPIC_API_KEY, apiKeyHelper, "/login managed key"),
// never something that could be a key itself.
func keySourceName(s string) string {
	s = strings.TrimSpace(s)
	if s == "" || len(s) > 40 || tokenLike.MatchString(s) {
		return ""
	}
	return s
}
