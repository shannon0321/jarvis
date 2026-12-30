// Command personad is the Persona server: hub, node, hook and mcp modes in one binary.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"

	"github.com/shannon0321/jarvis/server/internal/agentsend"
	"github.com/shannon0321/jarvis/server/internal/chatexport"
	"github.com/shannon0321/jarvis/server/internal/extmgr"
	"github.com/shannon0321/jarvis/server/internal/knowledgecli"
	"github.com/shannon0321/jarvis/server/internal/mcpscript"
	"github.com/shannon0321/jarvis/server/internal/modelhttp"
	"github.com/shannon0321/jarvis/server/internal/nodecmd"
	"github.com/shannon0321/jarvis/server/internal/nodecmd/dispatch"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/operations/backup"
	"github.com/shannon0321/jarvis/server/internal/outboxcli"

	"github.com/shannon0321/jarvis/server/internal/extension/sandbox"
	"github.com/shannon0321/jarvis/server/internal/extension/sourcevalidate"
	"github.com/shannon0321/jarvis/server/internal/hubcli"
	"github.com/shannon0321/jarvis/server/internal/managercli"
	"github.com/shannon0321/jarvis/server/internal/osproc"
	"github.com/shannon0321/jarvis/server/internal/supervise"
	"github.com/shannon0321/jarvis/server/internal/update"
	"github.com/shannon0321/jarvis/server/internal/voice"
	"github.com/shannon0321/jarvis/server/internal/volc"
)

// What the build wrote in (-X): the version for people, and for updates the channel
// (release / docker / dev), the build number (UTC YYYYMMDDHHMM), where the publisher's dl/ is, the commit it was
// built from ("-dirty" after it with changes not committed: a release has to contain it to be installed by itself),
// and for the Docker image the image it was built as (where to look for newer ones).
var (
	version   = "dev"
	channel   = ""
	build     = ""
	updateURL = ""
	commit    = ""
	image     = ""
)

func buildInfo() update.Build {
	b := update.Make(version, channel, build, updateURL)
	b.Commit, b.Image = commit, image
	return b
}

const usage = `usage:
` + nodecmd.LaunchUsage + `
` + hubcli.Usage + `
  personad hub tailcat-key  print the built-in manager's tailcat key (created the first time), for "node tailcat init --hub"
  personad assistant        the assistant (the Persona tab's) as its own process on the hub's bus; the hub starts it
                           unless hub.json says assistant.external (token: stdin or PERSONA_ASSISTANT_TOKEN)
  personad assistant drop-shared-tables [--yes]  drop the built-in manager's old tables from the hub's database, once
                           its data moved into its own (without --yes: list them)
  personad assistant north-star [--date YYYY-MM-DD] [--split RFC3339] [--tz Area/City] [--brief en] [--weekly]
                           read the interruption and availability north star from the databases, read-only
  personad manager join|run|install|uninstall|status
                           another manager made in the app: trade its install code, run it, install it as a service
                           (docs/assistant/managers.md; personad manager for the details)
` + nodecmd.NodeUsage + `
` + nodecmd.Usage + `
  personad supervise [--manager-only [--hub <hub address>]]
                           the hub and the built-in manager side by side in one container, each started again when it
                           stops
  personad voice            the built-in voice extension: the hub runs it (hub.json extensions, docs/extensions/extensions.md "Built-in voice extension")
  personad volc             the built-in Volcengine speech extension: the hub runs it (docs/extensions/volcengine-speech.md)
  personad extension …      extensions on the hub's machine: list, install, upgrade, rollback, enable, disable, config,
                           secret, uninstall, markets (docs/extensions/extensions.md "Command line"; personad extension for the details;
                           also personad ext …, and personad plugin … as before)
` + nodecmd.SysmonUsage + `
` + outboxcli.Usage + `
` + chatexport.Usage + `
` + agentsend.Usage + `
` + knowledgecli.Usage + `
` + mcpscript.Usage + `
  personad backup create|inspect|verify|restore …
                           verified whole-install backup and staged recovery (personad backup <command> -h)
  personad release manifest|verify|check-next …
                           build, verify, or compare release manifests
  personad update-watch <pending>
                           the watchdog the hub starts over its own update (docs/operations/hub-update.md "Updating")
  personad version [-v]     the version; -v adds the channel and build number`

// commandRole keeps the resident, its runners and its self-check on the
// executable that owns them. Combined installations without a role receipt
// continue to serve every command themselves.
func commandRole(args []string) string {
	switch args[0] {
	case "hub":
		if len(args) > 1 && args[1] == "tailcat-key" {
			return ""
		}
		return "hub"
	case "assistant", "manager", "extension", "ext", "plugin", "volc", "voice":
		return "manager"
	case "node-update-check", "node-update-watch":
		return ""
	case "node":
		if len(args) > 1 {
			switch args[1] {
			case "--service", "--attach", "--retire", "runner", "sign-install":
				return ""
			}
		}
	}
	if dispatch.NodeCommand(args[0]) {
		return "node"
	}
	return ""
}

func main() {
	if filepath.Base(os.Args[0]) == "knowledge" {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		code := knowledgecli.Main(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr)
		stop()
		os.Exit(code)
	}
	modelhttp.SetVersion(version)
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, named(usage))
		os.Exit(2)
	}
	if nodecmd.IsHelpArg(os.Args[1]) || os.Args[1] == "help" { // asked for: stdout and exit 0, as persona-hub and persona-manager
		fmt.Println(named(usage))
		return
	}
	if role := commandRole(os.Args[1:]); role != "" && !update.SplitOff() {
		self, err := os.Executable()
		if err != nil {
			log.Fatal(err)
		}
		path, err := update.ManagedBeside(context.Background(), self, role, "persona-"+role)
		if err != nil {
			log.Fatal(err)
		}
		if path != "" {
			finish(osproc.Exec(path, os.Args, os.Environ()))
			return
		}
	}
	if os.Args[1] == sandbox.ValidationRunCommand {
		os.Exit(sandbox.RunValidation(os.Args[2:]))
	}
	if os.Args[1] == sourcevalidate.Command {
		os.Exit(sourcevalidate.Run(os.Args[2:], os.Stdin, os.Stdout))
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var err error
	if os.Args[1] == "node" {
		if restarted, code, elevErr := osproc.EnsureNodeElevation(os.Args[1:], os.Args[2:]); elevErr != nil {
			finish(elevErr)
			return
		} else if restarted {
			os.Exit(code)
		}
	}
	if handled, nerr := nodecmd.Run(ctx, stop, os.Args[1:], nodecmd.Build{Version: version, Program: nodeproto.ProgramPersonad}); handled {
		finish(nerr)
		return
	}
	switch os.Args[1] {
	case "version", "--version", "-v":
		err = nodecmd.PrintVersion(os.Stdout, buildInfo(), len(os.Args) > 2 && os.Args[2] == "-v")
	case "knowledge":
		os.Exit(knowledgecli.Main(ctx, os.Args[2:], os.Stdin, os.Stdout, os.Stderr))
	case "outbox":
		err = outboxcli.Run(ctx, os.Args[2:], os.Stdout)
	case "agent":
		err = agentsend.Run(ctx, os.Args[2:], os.Stdin, os.Stdout, os.Stderr)
	case "chat":
		err = chatexport.Run(ctx, os.Args[2:], os.Stdout, os.Stderr)
	case "backup":
		err = backup.Run(ctx, os.Args[2:], os.Stdout, os.Stderr)
	case "release":
		err = runRelease(os.Args[2:])
	case "update-watch": // the old binary watching an update come up (hub/selfupdate.go)
		err = hubcli.UpdateWatch(ctx, os.Args[2:])
	case "hub":
		if len(os.Args) > 2 && os.Args[2] == "tailcat-key" { // the built-in manager's key, as before (managercli)
			err = managercli.TailcatKey("hub tailcat-key", os.Args[3:])
			break
		}
		if restarted, code, elevErr := osproc.EnsureHubElevation(os.Args[1:], os.Args[2:]); elevErr != nil {
			err = elevErr
		} else if restarted {
			os.Exit(code)
		} else {
			err = hubcli.Hub(ctx, buildInfo(), os.Args[2:])
		}
	case "assistant": // the assistant as its own process on the hub's bus (the hub starts it)
		if restarted, code, elevErr := osproc.EnsureAssistantElevation(os.Args[1:], os.Args[2:]); elevErr != nil {
			err = elevErr
		} else if restarted {
			os.Exit(code)
		} else {
			err = managercli.Assistant(ctx, buildInfo(), os.Args[2:], os.Stdin)
		}
	case "manager": // a manager made in the app: join, run, install as a service
		if restarted, code, elevErr := osproc.EnsureManagerElevation(os.Args[1:], os.Args[2:]); elevErr != nil {
			err = elevErr
		} else if restarted {
			os.Exit(code)
		} else {
			err = managercli.Manager(ctx, buildInfo(), os.Args[2:])
		}
	case "supervise":
		if !osproc.WantsHelp(os.Args[2:]) {
			if restarted, code, elevErr := osproc.EnsureElevated(os.Args[1:]); elevErr != nil {
				err = elevErr
				break
			} else if restarted {
				os.Exit(code)
			}
		}
		if err = supervise.Run(ctx, os.Args[2:], os.Stderr); errors.Is(err, supervise.ErrStopped) {
			os.Exit(1) // it said why in its log
		}
	case "voice":
		err = voice.Run(ctx)
	case "volc": // the built-in Volcengine speech extension's program
		err = volc.Run(ctx, version)
	case "extension", "ext", "plugin": // plugin: its name before #1844
		err = extmgr.ExtensionCommand(ctx, os.Args[2:], os.Stdin, os.Stdout, os.Stderr)
	default:
		fmt.Fprintln(os.Stderr, named(usage))
		os.Exit(2)
	}
	finish(err)
}

// finish reports how a command ended: a usage mistake with exit 2, -h with 0, any other error fatally.
func finish(err error) {
	if errors.Is(err, agentsend.ErrUnconfirmed) {
		os.Exit(1) // the command already printed its result
	}
	var ue usageError
	if errors.As(err, &ue) { // a usage mistake: what to type instead, exit 2 like the other usage mistakes
		fmt.Fprintln(os.Stderr, string(ue))
		os.Exit(2)
	}
	if errors.Is(err, flag.ErrHelp) { // -h on a subcommand's flags: the flag package printed its help, nothing failed
		os.Exit(0)
	}
	if err != nil {
		log.Fatal(err)
	}
}

// The usage helpers are the device commands' (nodecmd): one name for the program in all it prints.
type usageError = nodecmd.UsageError

func commandName() string      { return nodecmd.CommandName() }
func named(text string) string { return nodecmd.Named(text) }
