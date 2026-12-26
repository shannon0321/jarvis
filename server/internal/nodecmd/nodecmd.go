// Package nodecmd is the device's command line: what a computer runs for its node and its Agents (`node --stdio`,
// `node --attach`, `hook`, `mcp`, `ask`, `notify`, `launch`, …). The device's own
// program `persona-node` is this alone;
// `personad` dispatches the same commands here and adds the hub's and the manager's. It must
// not link the hub, the manager or the database (cmd/persona-node/main_test.go guards that).
package nodecmd

import (
	// A command started in a folder that does not answer: `tool` goes on from "/", the rest goes back to the folder
	// (internal/startdir moves it before Go's os package would wait for the folder; settle decides once os has started).
	_ "github.com/shannon0321/jarvis/server/internal/startdir/settle"

	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"runtime"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/extension/sandbox"
	"github.com/shannon0321/jarvis/server/internal/launchpolicy"
	"github.com/shannon0321/jarvis/server/internal/machineops"
	"github.com/shannon0321/jarvis/server/internal/mcpscript"
	"github.com/shannon0321/jarvis/server/internal/mcpserver"
	"github.com/shannon0321/jarvis/server/internal/node"
	"github.com/shannon0321/jarvis/server/internal/node/harness/agy/agyhost"
	"github.com/shannon0321/jarvis/server/internal/node/interactivetty"
	"github.com/shannon0321/jarvis/server/internal/node/pprofdiag"
	"github.com/shannon0321/jarvis/server/internal/node/residentrelay"
	"github.com/shannon0321/jarvis/server/internal/nodeclient"
	"github.com/shannon0321/jarvis/server/internal/nodeupdate"
	"github.com/shannon0321/jarvis/server/internal/office"
	"github.com/shannon0321/jarvis/server/internal/osproc"
	"github.com/shannon0321/jarvis/server/internal/procs"
	"github.com/shannon0321/jarvis/server/internal/scriptcli"
	"github.com/shannon0321/jarvis/server/internal/toolcli"
	"github.com/shannon0321/jarvis/server/internal/ttyexec"
	"github.com/shannon0321/jarvis/server/internal/update"
)

// Build is what the program was built as (its -X flags).
type Build struct {
	Version string
	Program string // nodeproto.ProgramPersonad or ProgramPersonaNode: what node.info says the node runs as
}

// PrintVersion prints the version installation scripts and updaters accept.
func PrintVersion(out io.Writer, b update.Build, verbose bool) error {
	_, err := fmt.Fprintln(out, b.Version)
	if err == nil && verbose {
		_, err = fmt.Fprintf(out, "channel %s, build %d\n", b.Channel, b.Number)
	}
	return err
}

// Usage is the device commands' part of the usage text (the node part is NodeUsage).
const Usage = `  personad hook             Claude Code hook entry (reads hook JSON on stdin)
  personad mcp              Claude Code MCP server (stdio)
  personad ask "question" [--options a,b,c] [--timeout 10m] [--require-remote]
                           block until the question is answered on the phone; exit 0 allowed / option chosen (printed),
                           1 denied, 2 usage, 3 timeout, 4 phone unreachable (docs/integrations/script-cli.md)
  personad notify "title" [body] [--silent] [--error] [--strict]
                           one notification to the phone; exit 0 whatever happens unless --strict (docs/integrations/script-cli.md)
  personad decision raise --file decision.json | get <id> | withdraw <id>
                           raise a rich owner decision without waiting, then poll or withdraw it (docs/integrations/script-cli.md)
  personad tool <tool> [<json args> | -] | --cli <connector> [--format json|text] <words…>
                           a connector's tools from the assistant's shell, or an Agent's own tools from its pane
                           (AGENTS/protocol/connector-protocol.md "Command line"; personad tool --help)
` + ttyexec.Usage + `
  personad office docx|pptx|xlsx|check …
                           write a Word document or a deck from Markdown, a workbook from JSON / CSV, or say what is in
                           one (the office skill): personad office --help
  personad ops storage|hotspots|toolchain|network|ports|processes|services|service-logs|mcp|skill …
                           on-demand read-only machine diagnostics CLI, stdio MCP server, and opt-in skill manager: personad ops --help
  personad claude-plugin status|install|uninstall|on|off
                           the Persona plugin for Claude Code on this computer, as JSON (persona-link plugin says it in
                           words; docs/operations/link.md "Claude Code plugin")
  personad codex-start <file>
                           run the Codex launcher in file (written by the node, removed once read) with the first
                           message as its last argument, no shell in between (docs/integrations/codex.md "Starting from the phone")
`

// SysmonUsage is `sysmon`'s line in the usage text.
const SysmonUsage = `  personad sysmon [n]       print this machine's system info and 1 + n metric samples (n default 3, at most 8640,
                           every 10 s), with what they cost`

// LaunchUsage is `launch`'s line in the usage text.
const LaunchUsage = `  personad launch <name> …   run a managed CLI launcher from Settings › Models (using the local node)`

// Run runs args (args[0] is the command) when it is a device command, and says whether it was. stop undoes the caller's
// signal handling (launch execs claude and leaves signals as they came). A command that has an exit code of its own
// exits here; err is for the caller to report (UsageError: print it and exit 2).
func Run(ctx context.Context, stop func(), args []string, b Build) (handled bool, err error) {
	if len(args) == 0 {
		return false, nil
	}
	rest := args[1:]
	switch args[0] {
	case mcpscript.Command:
		return true, mcpscript.Run(ctx, rest, os.Stdin, os.Stdout, os.Stderr)
	case sandbox.RunCommand:
		stop()
		os.Exit(sandbox.Run(rest, os.Stderr))
	case sandbox.AgentExecCommand:
		stop()
		return true, sandbox.RunAgentExec(rest)
	case "node":
		return true, runNode(ctx, rest, b)
	case "hook":
		nodeclient.RunHook(ctx, rest, os.Stdin, os.Stdout)
	case "launch": // a launcher kept in Settings › Models: its settings from the local node, then claude
		if len(rest) < 1 {
			return true, UsageError("usage: " + CommandName() + " launch <launcher> [claude args…]")
		}
		return true, runLaunch(stop, rest[0], rest[1:]) // launch.go: bounded wait for the node, Ctrl-C ends it
	case "model-source": // final Codex provider attribution, after launcher expansion
		return true, node.ModelSourceLaunch(rest)
	case "codex-start": // a Codex launcher with the phone's first message, read from a file (node/codex_start.go)
		return true, node.CodexStart(rest)
	case "tab-start": // a command a runtime gave to resume its session in a new tab (`pi --session …`, node/pi.go)
		return true, node.CodexStart(rest)
	case "mcp":
		procs.AtStartCap(2)
		return true, mcpserver.Serve(ctx, b.Version, os.Stdin, os.Stdout)
	case "node-launch-env":
		return true, launchpolicy.WriteShell(os.Stdout, rest, os.Environ())
	case "node-agy-host":
		if len(rest) != 1 {
			return true, UsageError("usage: " + CommandName() + " node-agy-host <host directory>")
		}
		return true, agyhost.Run(rest[0])
	case "node-agy-mcp":
		procs.AtStartCap(2)
		if len(rest) == 0 {
			return true, mcpserver.ServeAgy(ctx, b.Version, os.Stdin, os.Stdout, nil)
		}
		if len(rest) != 1 {
			return true, UsageError("usage: " + CommandName() + " node-agy-mcp <host directory>")
		}
		binding, home, err := agyhost.MCP(rest[0])
		if err != nil {
			return true, err
		}
		for key, value := range map[string]string{
			"PERSONA_HOME": home, "PERSONA_SESSION_ID": binding.SessionID,
		} {
			if err := os.Setenv(key, value); err != nil {
				return true, err
			}
		}
		return true, mcpserver.ServeAgy(ctx, b.Version, os.Stdin, os.Stdout, func() (string, error) {
			current, _, err := agyhost.MCP(rest[0])
			if err != nil || current.SessionID != binding.SessionID || current.Ticket == "" {
				return "", errors.New("Antigravity session tool ticket is unavailable")
			}
			return current.Ticket, nil
		})
	case "tool": // a connector's tools and command line from the assistant's shell (internal/toolcli)
		if dir := os.Getenv(agyhost.HostDirEnv); dir != "" && len(rest) > 0 && assistantwire.IsA2ATool(rest[0]) {
			binding, home, err := agyhost.MCP(dir)
			if err != nil {
				return true, err
			}
			for key, value := range map[string]string{"PERSONA_HOME": home, "PERSONA_SESSION_ID": binding.SessionID, "PERSONA_SESSION_TOOL_TICKET": binding.Ticket} {
				if err := os.Setenv(key, value); err != nil {
					return true, err
				}
			}
		}
		os.Exit(toolcli.Main(ctx, rest, os.Stdin, os.Stdout, os.Stderr))
	case "tty-exec":
		os.Exit(ttyexec.Main(ctx, rest, os.Stdout, os.Stderr))
	case interactivetty.RunnerCommand:
		return true, interactivetty.Runner(ctx, rest)
	case "ask": // a script asks the phone (internal/scriptcli)
		os.Exit(scriptcli.Ask(ctx, rest, os.Stdin, os.Stdout, os.Stderr))
	case "notify":
		os.Exit(scriptcli.Notify(ctx, rest, os.Stdout, os.Stderr))
	case "decision":
		os.Exit(scriptcli.Decision(ctx, rest, os.Stdin, os.Stdout, os.Stderr))
	case "office":
		os.Exit(office.Main(rest, os.Stdout, os.Stderr))
	case "ops":
		os.Exit(machineops.Main(ctx, b.Version, rest, os.Stdin, os.Stdout, os.Stderr))
	case "claude-plugin": // the Persona plugin for Claude Code here, as JSON (node/claudeplugin.go; persona-link plugin)
		os.Exit(node.ClaudePluginCommand(ctx, rest, os.Stdout, os.Stderr))
	case "sysmon":
		n, err := sysmonCount(rest)
		if err != nil {
			return true, UsageError(err.Error())
		}
		runSysmon(ctx, n)
	case "node-update-check":
		return true, json.NewEncoder(os.Stdout).Encode(nodeupdate.Check{Version: b.Version, OS: runtime.GOOS, Arch: runtime.GOARCH, Program: b.Program, ResidentHandover: node.ResidentHandoverSupported, ResidentService: residentServiceSupported})
	case "node-update-watch":
		return true, runNodeUpdateWatch(ctx, rest)
	default:
		return false, nil
	}
	return true, nil
}

// serveProfiles serves the node's Go profiles on the loopback address pprofdiag.EnvAddr names until ctx ends; off when
// it names none. A node that serves itself does: the resident one once it is the resident (runResident), one on stdio
// here; a relay to a resident one does not.
func serveProfiles(ctx context.Context, logf func(string, ...any)) {
	if _, err := pprofdiag.Start(ctx, os.Getenv(pprofdiag.EnvAddr), logf); err != nil {
		logf("pprof: %v", err)
	}
}

// runNode is `node …`: the node protocol on stdin / stdout (relayed to a resident node when one runs), the resident
// node, tailcat, doctor, reset-uid.
func runNode(ctx context.Context, args []string, b Build) error {
	if len(args) == 1 && IsHelpArg(args[0]) {
		os.Stdout.WriteString(Named(NodeUsage) + "\n")
		return nil
	}
	if len(args) > 0 {
		switch args[0] {
		case "--serving-version":
			if err := noExtraArgs("node --serving-version", args[1:]); err != nil {
				return err
			}
			return printResidentVersion(ctx, os.Stdout)
		case "--attach", "--service", "--retire":
			osproc.SealInherited()
			osproc.ReapInherited()
			if args[0] == "--retire" {
				return retireResident(ctx, args[1:])
			}
			if args[0] == "--service" {
				if err := noExtraArgs("node --service", args[1:]); err != nil {
					return err
				}
				return runResidentService(ctx, b)
			}
			supervised, err := residentArgs(args[1:])
			if err != nil {
				exitNodeUsage(err)
			}
			if !supervised && legacyService(runtime.GOOS, os.Getenv, os.Getpid(), os.Getppid()) {
				log.Printf("node --attach: started by the service manager, runs as its service (node --service)")
				node.DropResidentHandover()
				return runResidentService(ctx, b)
			}
			procs.AtStart()
			return runResident(ctx, b, supervised)
		case "runner":
			procs.AtStart()
			return runNodeRunner(ctx, args[1:], b)
		case "tailcat":
			return runNodeTailcat(ctx, args[1:])
		case "doctor":
			failed, err := node.DoctorCommand(ctx, args[1:], os.Stdout)
			if err == nil && failed {
				os.Exit(1)
			}
			return err
		case "reset-uid":
			if err := noExtraArgs("reset-uid", args[1:]); err != nil {
				exitNodeUsage(err)
			}
			return resetMachineUID()
		}
	}
	if err := checkNodeStdioArgs(args); err != nil {
		exitNodeUsage(err)
	}
	// What a parent left inheritable (an older hub's listening socket, through its manager) stops here, not in every
	// agent and program the node starts. Here, not in main: other commands of this binary hand descriptors on by exec.
	osproc.SealInherited()
	procs.AtStart() // the resident node's too, above
	relayed, err := residentrelay.Relay(ctx, node.AttachSocketPath(), os.Stdin, os.Stdout)
	if relayed {
		if errors.Is(err, io.EOF) {
			err = nil
		}
		return err
	}
	// Serving itself, it starts children: whatever a parent that exec'd into it left is reaped first, as the resident
	// node does above. A relay starts none, so it skips the scan.
	osproc.ReapInherited()
	serveProfiles(ctx, log.Printf)
	n, err := node.New(b.Version)
	if err != nil {
		return err
	}
	n.Program = b.Program
	if err = n.ServeStdio(ctx); errors.Is(err, io.EOF) {
		err = nil
	}
	stop, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	n.StopUnusedHerdr(stop) // a herdr it started and nobody used does not outlive it (#10114)
	return err
}
