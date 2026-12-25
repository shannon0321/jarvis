package gates

// The Agents' own Cua Driver, kept away from System Settings and macOS's permission prompts (#4349, the follow-up of
// #4336). The assistant's computer_run goes through the
// manager, which refuses those (extmgr/computer_protected.go). An Agent Persona starts may have Cua Driver's own MCP
// server, or run `cua-driver call` in Bash; neither goes through the hub. The sessions Persona starts load PreToolUse
// hooks for both (doctor.go hookSettingsForOS, on a Mac): this decides them here, at once, with no card, by the same
// rules (protectedapps.Look.Check): a call is refused when it could reach System Settings or a prompt, not because
// one is open (#7560). Reads pass. What a script does once it runs, the sessions the user starts themselves (their
// global hooks only report, globalhooks.go), and any other program driving the screen are not covered.

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/protectedapps"
	"github.com/shannon0321/jarvis/server/internal/shellcmd"
)

// CUATool is the Cua Driver tool of an MCP tool name, "" for one of another server: mcp__<server>__<tool> with
// "cua" in the server's name (cua-driver, or whatever the user named it).
func CUATool(name string) string {
	rest, ok := strings.CutPrefix(name, "mcp__")
	if !ok {
		return ""
	}
	i := strings.LastIndex(rest, "__")
	if i <= 0 || !strings.Contains(strings.ToLower(rest[:i]), "cua") {
		return ""
	}
	return rest[i+2:]
}

// cuaVerdict is why a Cua Driver tool call is refused, "" to let it go (protectedapps.Look.Check, the same rules as
// the assistant's computer_run). args nil: they could not be read (a `cua-driver call` given its input some other
// way), so it is refused unless the tool only reads.
func (g *Gate) CUAVerdict(ctx context.Context, tool string, args json.RawMessage) string {
	if g.deps.OS != "darwin" || !protectedapps.Acts(tool) {
		return ""
	}
	var object map[string]json.RawMessage
	if args == nil || json.Unmarshal(args, &object) != nil {
		return "Refused: Persona could not read this cua-driver call's arguments to check them. Give them as one JSON " +
			"object after the tool's name, or use the Cua Driver MCP tools."
	}
	look := protectedapps.NewLook(func(tool string, in map[string]any) (json.RawMessage, bool) { return g.deps.ReadCUA(ctx, tool, in) }, nil)
	return look.Check("this Mac", tool, args).Why
}

// cuaCall is one `cua-driver call <tool> [json]` of a Bash command; args nil when it has none there (read from stdin).
type CUACall struct {
	Tool string
	Args json.RawMessage
}

// cuaFlagsWithValue: `cua-driver call` options that take the next word.
var cuaFlagsWithValue = map[string]bool{"--screenshot-out-file": true, "--socket": true}

// cuaCallText looks like a cua-driver call somewhere in a command: what cannot be followed is refused only then.
var cuaCallText = lazyre.New(`cua-driver\S*\s+call\b`)

// cuaCalls is the `cua-driver call`s a Bash command runs: cua-driver as the program of a simple command (after
// variable assignments and wrappers such as env or timeout), in a command substitution, or in a script a shell or eval
// is given (shell_words.go, as the other gates read a command). A mention of cua-driver as an argument (grep, a commit
// message) is none. ok is false when a command that looks like a cua-driver call cannot be followed (a heredoc, a
// subshell, unbalanced quotes): the gate then refuses rather than guess. This is a best effort: a shell can drive the
// screen in other ways.
func CUACalls(cmd string) (calls []CUACall, ok bool) {
	return cuaCallsDepth(cmd, 0)
}

func cuaCallsDepth(cmd string, depth int) (calls []CUACall, ok bool) {
	if !strings.Contains(cmd, "cua-driver") {
		return nil, true
	}
	segs, ok := shellcmd.Split(cmd)
	if !ok {
		return nil, !cuaCallText.MatchString(cmd)
	}
	follow := func(script string) bool {
		if depth > 2 {
			return !cuaCallText.MatchString(script)
		}
		inner, ok := cuaCallsDepth(script, depth+1)
		calls = append(calls, inner...)
		return ok
	}
	for _, seg := range segs {
		for _, nested := range seg.Nested {
			if !follow(nested) {
				return nil, false
			}
		}
		words := seg.Words
		for len(words) > 0 && IsAssignment(words[0]) {
			words = words[1:]
		}
		words, parsed := UnwrapCommand(words)
		if !parsed {
			if cuaCallText.MatchString(strings.Join(words, " ")) {
				return nil, false
			}
			continue
		}
		if len(words) == 0 {
			continue
		}
		script := ""
		if i := ShellScriptIndex(words); i >= 0 {
			script = words[i]
		} else if words[0] == "eval" {
			script = strings.Join(words[1:], " ")
		}
		if script != "" && !follow(script) {
			return nil, false
		}
		if filepath.Base(words[0]) != "cua-driver" {
			continue
		}
		words = words[1:]
		if len(words) == 0 || words[0] != "call" {
			continue // another subcommand: status, permissions, mcp, …
		}
		words = words[1:]
		for len(words) > 0 && strings.HasPrefix(words[0], "-") {
			if cuaFlagsWithValue[words[0]] && len(words) > 1 {
				words = words[1:]
			}
			words = words[1:]
		}
		if len(words) == 0 {
			return nil, false
		}
		c := CUACall{Tool: words[0]}
		if len(words) > 1 && json.Valid([]byte(words[1])) {
			c.Args = json.RawMessage(words[1])
		}
		calls = append(calls, c)
	}
	return calls, true
}

// cuaBashVerdict is why a Bash command running cua-driver is refused, "" to let it go.
func (g *Gate) CUABashVerdict(ctx context.Context, cmd string) string {
	calls, ok := CUACalls(cmd)
	if !ok {
		return "Refused: Persona could not follow this command's cua-driver call to check it. Run `cua-driver call " +
			"<tool> '<json>'` as a plain command, or use the Cua Driver MCP tools."
	}
	for _, c := range calls {
		if why := g.CUAVerdict(ctx, c.Tool, c.Args); why != "" {
			return why
		}
	}
	return ""
}
