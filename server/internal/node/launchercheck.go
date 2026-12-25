package node

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/aiwire"
	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/shellcmd"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// launcherCheckDir starts the name of the temp directory a check runs in; Claude Code names the projects directory it
// keeps for it after it, which is how the session list tells a check's leftovers from the user's sessions.
const launcherCheckDir = "persona-check-"

// launcherCheckTimeout bounds Settings › Models' "Test": no answer by then is a failure (a variable for the tests).
// A request through a shared gateway queues behind the account's other traffic; 150 seconds outlasts the queue of a
// health round burst (2026-11-13: 90 seconds did not).
var launcherCheckTimeout = 150 * time.Second

// launcherCheckWith answers launchers.check: whether launcher name answers. Its driver asks it, the way it runs a
// session; an assistant's turn (o.assistantTurn) is asked the way the assistant's own engine for the CLI runs one, where
// it has one (launchercheck_assistant.go). An error says that nobody could be asked now, which is no word on the launcher.
func (n *Node) launcherCheckWith(ctx context.Context, name string, o launcherCheckOpts) (proto.LauncherCheck, error) {
	failed := func(agent string, why string) (proto.LauncherCheck, error) {
		return proto.LauncherCheck{Agent: agent, Error: why}, nil
	}
	if proto.IsExternalLauncher(name) {
		return failed("claude", externalRefusal(ctx, "adapter_probe_unsupported").Error())
	}
	if o.model != "" && !proto.ValidModelID(o.model) {
		return failed("", "invalid model")
	}
	if !shellcmd.NameRe.MatchString(name) {
		return failed("", fmt.Sprintf("invalid launcher %q", name))
	}
	if isCodexAppLauncher(name) {
		return failed("codex", codexAppCheckMsg)
	}
	if err := n.runnableLauncher(ctx, name, o.configured || name == "claude"); err != nil {
		return failed("", err.Error())
	}
	agent := n.launcherModelsAgent(ctx, name, o.agentType)
	if argv, ok := n.codexArgv(name); ok && n.codexOnSharedDaemon(argv) {
		// A run of its own passes while a start, which joins the shared daemon, cannot.
		if err := codexDaemonSocketGone(n.codexHome()); err != nil {
			return failed("codex", err.Error())
		}
	}
	dir, err := os.MkdirTemp("", launcherCheckDir)
	if err != nil {
		return failed("", err.Error())
	}
	defer os.RemoveAll(dir)
	defer n.removeCheckProject(dir) // what Claude Code keeps of the run, whoever started it in dir
	prompt := prompts.RenderLauncherCheck()
	if o.assistantTurn && n.assistantRuntime(name) == nil {
		if check, ran := n.assistantTurnCheck(ctx, name, agent, dir, prompt, o); ran {
			return check, nil
		}
	}
	h := n.launcherDriver(name, agent)
	if h == nil {
		return proto.LauncherCheck{}, errDriverAway(ctx, agent)
	}
	check, asked := n.runtimeLauncherCheck(ctx, h, name, dir, prompt, o.model)
	if !asked {
		return failed(agent, i18n.T(i18n.From(ctx), "rpc-errors.launcher_check_unsupported", i18n.Args{"runtime": h.label()}))
	}
	return check, nil
}

// checkOutput is what a check printed, as its error says it: terminal escapes and the shell's startup noise gone, keys,
// URLs and IPs redacted (the escapes around an address are stripped first, so one a prompt wrapped still matches), and
// the result summarized to its error line.
func checkOutput(text string) string {
	return textfmt.LauncherErrorSummary(redactCheck(textfmt.StripTerminalEscapes(text)), 400)
}

var (
	checkURL = lazyre.New(`(?i)\b[a-z][a-z0-9+.-]*://[^\s"'<>]+`)
	checkIP  = lazyre.New(`\b\d{1,3}(\.\d{1,3}){3}(:\d+)?\b`)
)

// redactCheck keeps keys, gateway URLs and addresses out of a check's error (it is shown and may be logged).
func redactCheck(s string) string {
	return checkIP.ReplaceAllString(checkURL.ReplaceAllString(redactSecrets(s), "<url>"), "<ip>")
}

// withoutResultLines is what claude printed besides its JSON result.
func withoutResultLines(text string) string {
	var keep []string
	for _, l := range strings.Split(text, "\n") {
		if !strings.Contains(l, `"is_error"`) {
			keep = append(keep, l)
		}
	}
	return strings.TrimSpace(strings.Join(keep, "\n"))
}

type claudeOut struct {
	result  string
	subtype string
	isError bool
	bare    bool // an error whose result was empty: it says only its subtype
	model   string
	millis  int
	usage   aiwire.Usage
}

// claudeResult reads `claude -p --output-format json`'s answer: the last line that holds a JSON object, from its first
// "{" that starts one (an interactive zsh may print banners first, and a shell integration's escape codes on the same
// line, #3412).
func claudeResult(out string) (claudeOut, bool) {
	// Escape sequences the shell integration leaves around the line (or on it) must not reach the JSON parser.
	lines := strings.Split(textfmt.StripTerminalEscapes(out), "\n")
	for l := len(lines) - 1; l >= 0; l-- {
		line := lines[l]
		for i := strings.IndexByte(line, '{'); i >= 0; {
			if r, ok := claudeResultJSON(line[i:]); ok {
				return r, true
			}
			next := strings.IndexByte(line[i+1:], '{')
			if next < 0 {
				break
			}
			i += 1 + next
		}
	}
	return claudeOut{}, false
}

func claudeResultJSON(body string) (claudeOut, bool) {
	var r struct {
		Result     string                     `json:"result"`
		IsError    bool                       `json:"is_error"`
		Subtype    string                     `json:"subtype"`
		DurationMS int                        `json:"duration_ms"`
		ModelUsage map[string]json.RawMessage `json:"modelUsage"`
		Usage      json.RawMessage            `json:"usage"`
	}
	if json.Unmarshal([]byte(strings.TrimSpace(body)), &r) != nil || (r.Result == "" && r.Subtype == "" && r.ModelUsage == nil) {
		return claudeOut{}, false
	}
	c := claudeOut{result: r.Result, subtype: r.Subtype, isError: r.IsError || (r.Subtype != "" && r.Subtype != "success"), millis: r.DurationMS}
	if c.isError && c.result == "" {
		c.result, c.bare = r.Subtype, true
	}
	// Missing or malformed usage must not turn a valid answer into an error.
	var usage aiwire.Usage
	if len(r.Usage) > 0 && json.Unmarshal(r.Usage, &usage) == nil {
		c.usage = usage
	}
	for m := range r.ModelUsage {
		if c.model == "" || len(m) > len(c.model) { // the main model; the small one is usually a prefix-free other name
			c.model = m
		}
	}
	return c, true
}

func clipText(s string, n int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) > n {
		return string(r[:n]) + "…"
	}
	return string(r)
}

// removeCheckProject removes the projects directory Claude Code keeps for the check's temp directory dir: it makes one
// (holding an empty memory directory) even under --no-session-persistence, and a claude without the flag writes the
// transcript there. The name is the encoded path of dir (as assistantProject encodes), so only that one goes; on macOS
// Claude Code encodes the resolved path while MkdirTemp returns the symlinked one (/var → /private/var), so both names go.
func (n *Node) removeCheckProject(dir string) {
	names := []string{nonAlnum.ReplaceAllString(dir, "-")}
	if real, err := filepath.EvalSymlinks(dir); err == nil && real != dir {
		names = append(names, nonAlnum.ReplaceAllString(real, "-"))
	}
	for _, p := range n.projectDirs() {
		for _, name := range names {
			_ = os.RemoveAll(filepath.Join(p, name))
		}
	}
}

// isLauncherCheckProject: base is the name of the projects directory Claude Code keeps for a launcher check's temp
// directory ("<temp parent>/persona-check-<digits>", or an older node's prefix; the temp parent differs by machine).
// A fast first cut on the name only: the user may have a directory of their own with a similar name, so the caller
// checks where the run started before dropping the transcript (isLauncherCheckRun).
func isLauncherCheckProject(base string) bool {
	for _, prefix := range []string{launcherCheckDir, compat.LauncherCheckDir} {
		i := strings.LastIndex(base, "-"+prefix)
		if i < 0 {
			continue
		}
		digits := base[i+1+len(prefix):]
		if digits != "" && strings.Trim(digits, "0123456789") == "" {
			return true
		}
	}
	return false
}

// isLauncherCheckDir: dir is the temp directory a launcher check runs in ("<temp parent>/persona-check-<digits>", or
// an older node's prefix), or "" (unknown).
func isLauncherCheckDir(dir string) bool {
	for _, prefix := range []string{launcherCheckDir, compat.LauncherCheckDir} {
		i := strings.LastIndex(dir, "/"+prefix)
		if i < 0 {
			continue
		}
		digits := dir[i+1+len(prefix):]
		if digits != "" && strings.Trim(digits, "0123456789") == "" {
			return true
		}
	}
	return false
}
