// Package harness adapts Persona's native engine drivers to the canonical bus.
package harness

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"

	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/host"
	"github.com/shannon0321/jarvis/server/internal/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/node/harness/codex/speed"
	"github.com/shannon0321/jarvis/server/internal/node/harness/skillscope"
	"github.com/shannon0321/jarvis/server/internal/node/harness/slashcommands"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/turnmodel"
)

type StartRoute uint8

const (
	StartClaude StartRoute = iota + 1
	StartCodex
	StartRuntime
)

// Profile is what the node's own drivers need to know of a CLI beyond its declaration (harnesspolicy.Engine).
type Profile struct {
	ID        string
	Route     StartRoute
	switching TerminalSwitch
	Family    harnesspolicy.Family // the engine declaration's
	// HerdrIntegration: herdr ships an integration that recognizes the CLI by HERDR_AGENT.
	HerdrIntegration        bool
	NativeTitle             bool
	TerminalTurn            bool
	SidechainFiles          bool
	SlashCommands           bool
	SlashDisableArgument    string
	SlashProfileEnvironment string
	Hooks                   BridgeHooks

	TerminalExitConfirmation bool
	// CompactionHook: a terminal or assistant session of the CLI runs Persona's PreCompact hook before it compacts, so the
	// node says none of its compactions itself (generated_session_config.go; a runtime loads no hooks).
	CompactionHook bool

	// SkillScope confines the CLI's skills to the conversation directory's (skillscope.Project); nil when it cannot.
	SkillScope skillscope.Adapter
}

func Profiles() []Profile {
	profiles := []Profile{
		{ID: "claude", SlashDisableArgument: "--disable-slash-commands", SlashProfileEnvironment: "CLAUDE_CONFIG_DIR", Hooks: BridgeHooks{Commands: slashcommands.Claude(), Session: turnmodel.ApplyOverview, Context: MessagesContext()}, Route: StartClaude, HerdrIntegration: true, SidechainFiles: true, SkillScope: skillscope.Claude, CompactionHook: true},
		{ID: "codex", Hooks: BridgeHooks{Commands: slashcommands.Codex(), Models: []CatalogHook[proto.LauncherModels]{speed.Catalog}, Session: turnmodel.ApplyOverview, Context: AppServerContext()}, Route: StartCodex, HerdrIntegration: true, NativeTitle: true, TerminalTurn: true, TerminalExitConfirmation: true, SkillScope: skillscope.Codex},
		{ID: "agy", Hooks: BridgeHooks{Commands: slashcommands.Agy(), Session: turnmodel.ApplyOverview, Context: ACPContext()}, Route: StartRuntime, HerdrIntegration: true, SkillScope: skillscope.Agy},
		{ID: "runtime", Route: StartRuntime},
	}
	for i := range profiles {
		p := &profiles[i]
		e, shipped := harnesspolicy.EngineOf(p.ID)
		p.Family, p.SlashCommands = e.Family, shipped
		p.switching = terminalSwitch(e, p.Route)
		id := p.ID
		p.Hooks.Models = append(p.Hooks.Models, func(_ context.Context, catalog proto.LauncherModels) (proto.LauncherModels, error) {
			return modelcatalog.Project(id, catalog), nil
		})
		if p.SlashCommands {
			p.Hooks.Slash = []CatalogHook[SlashProjection]{nativeSlashProjector(p.Hooks.Commands.Terminal)}
		}
	}
	return profiles
}

// BuiltinStartRoute returns the registered startup path for a built-in profile.
func BuiltinStartRoute(id string) StartRoute { return builtinProfile(id).Route }

// FamilyOf is the protocol family of a built-in engine, "" for any other.
func FamilyOf(id string) harnesspolicy.Family { return builtinProfile(id).Family }

// HerdrIntegration reports whether herdr recognizes the built-in engine id by HERDR_AGENT.
func HerdrIntegration(id string) bool { return builtinProfile(id).HerdrIntegration }

func builtinProfile(id string) Profile {
	for _, profile := range builtinProfiles() {
		if profile.ID == id {
			return profile
		}
	}
	return Profile{}
}

// builtinProfiles is Profiles, built once for the lookups above.
var builtinProfiles = sync.OnceValue(Profiles)

func nativeSlashProjector(terminal func(string) bool) CatalogHook[SlashProjection] {
	return func(_ context.Context, input SlashProjection) (SlashProjection, error) {
		if input.Disabled {
			input.Catalog.Commands = []proto.SlashCommand{}
		} else {
			input.Catalog.Commands = slashcommands.Project(input.Catalog.Commands, input.Headless, terminal)
		}
		return input, nil
	}
}

type RPC func(context.Context, string, json.RawMessage) (any, error)

type Native struct {
	profile Profile
	display NativeDisplay
	bridge  Bridge
}

func New(p Profile, display NativeDisplay) *Native {
	return &Native{profile: p, display: display, bridge: NewBridge(p.Hooks)}
}

func (a *Native) Bridge() Bridge {
	if a == nil {
		return Bridge{}
	}
	return a.bridge
}
func (a *Native) HasSlashCommands() bool { return a != nil && a.profile.SlashCommands }

func (a *Native) SlashProfileEnvironment() string {
	if a == nil {
		return ""
	}
	return a.profile.SlashProfileEnvironment
}

func (a *Native) SlashDisableArgument() string { return a.profile.SlashDisableArgument }

// CompactionHook reports whether the CLI tells Persona's hooks of its own compactions.
func (a *Native) CompactionHook() bool { return a != nil && a.profile.CompactionHook }

// SkillScope is the harness's skill scope adapter, nil for none.
func (a *Native) SkillScope() skillscope.Adapter {
	if a == nil {
		return nil
	}
	return a.profile.SkillScope
}

func (a *Native) ProjectSession(row *proto.Session) {
	row.ProjectHistory()
	if hook := a.Bridge().hooks.Session; hook != nil {
		// A stopped terminal with an unknown launch must still ask for resume parameters.
		if row.Status != proto.StatusOffline && row.Status != proto.StatusInterrupted {
			row.Launcher = row.ModelLauncher()
		}
		hook(row)
	}
}

func (a *Native) DecorateChannels(row *proto.Session) {
	caps := row.Capabilities
	if caps == nil || caps.Harness == nil || !caps.Send || row.Assistant ||
		row.AgentSurface == "desktop" || row.Starting || row.Status == proto.StatusOffline {
		return
	}
	slash := a.HasSlashCommands() && row.PendingSwitch == nil &&
		(row.SourceKind == proto.SourceRuntime || !row.AwaitingFirstMessage && host.ParsePane(row.PaneID).Kind == host.Herdr)
	var moves TerminalSwitch
	if row.SourceKind == "" && row.PaneID != "" && caps.Terminal && !row.IsSubagent && !row.Archived {
		moves = a.TerminalSwitch()
	}
	if !slash && moves.Agent == "" {
		return
	}
	copy, descriptor := *caps, *caps.Harness
	if slash {
		descriptor.SlashCommands = true
	}
	if moves.Agent != "" {
		descriptor.LauncherSwitchPolicy, descriptor.EngineHandoffTarget = moves.LauncherPolicy, moves.HandoffTarget
	}
	copy.Harness = &descriptor
	row.Capabilities = &copy
}

// DecorateSession names a row the way its CLI does (NativeDisplay).
func (a *Native) DecorateSession(row *proto.Session) {
	if a.display.Title != nil {
		a.display.Apply(row)
	}
}

func (a *Native) Route() StartRoute         { return a.profile.Route }
func (a *Native) UsesNativeTitle() bool     { return a.profile.NativeTitle }
func (a *Native) ReadsSidechainFiles() bool { return a != nil && a.profile.SidechainFiles }

// ConfirmsTerminalExit reports whether the CLI has a native exit confirmation window.
func (a *Native) ConfirmsTerminalExit() bool {
	return a != nil && a.profile.TerminalExitConfirmation
}

type TerminalSubmission struct {
	Prompt      func() error
	TypeIntoBox func() error
	Verify      func() error
	Delivery    func(error) error
}

// SubmitTerminal chooses the native path and verifies submission where the driver can observe it.
func (a *Native) SubmitTerminal(p TerminalSubmission) error {
	check := a != nil && a.profile.TerminalTurn
	err := p.Prompt()
	if check && errors.Is(err, host.ErrAgentBlocked) {
		err = p.TypeIntoBox()
	}
	if err = p.Delivery(err); err != nil {
		return err
	}
	if check {
		return p.Verify()
	}
	return nil
}

// CommandOnly: text is one line that is a slash command, with or without arguments ("/compact", "/model opus"),
// and no picture goes with it. A path ("/data/logs") or a message of several lines is not.
func CommandOnly(text string, images int) bool {
	return images == 0 && !strings.ContainsAny(strings.TrimSpace(text), "\r\n") && CommandWord(text) != ""
}

// CommandWord is the lower-cased command at the start of text ("/compact"), "" when text does not start with one.
func CommandWord(text string) string {
	word, _, _ := strings.Cut(strings.TrimSpace(text), " ")
	if len(word) < 2 || word[0] != '/' || !isASCIILetter(rune(word[1])) {
		return ""
	}
	for _, r := range word[2:] {
		if !isASCIILetter(r) && (r < '0' || r > '9') && r != '_' && r != '-' && r != ':' {
			return ""
		}
	}
	return strings.ToLower(word)
}

func isASCIILetter(r rune) bool { return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' }

// TerminalOnlyCommand protects manual input as well as picker selections.
// Only the current driver can make a terminal command invocable as a prompt.
func TerminalOnlyCommand(agent, text string, commands []proto.SlashCommand) bool {
	text = strings.TrimSpace(text)
	if !strings.HasPrefix(text, "/") || strings.ContainsAny(text, "\r\n") {
		return false
	}
	word := strings.Fields(text)[0]
	terminal := builtinProfile(agent).Hooks.Commands.Terminal
	return terminal != nil && terminal(word) && !slices.ContainsFunc(commands, func(c proto.SlashCommand) bool {
		return c.Execution == proto.SlashExecutionPrompt && strings.TrimPrefix(c.Name, "/") == word[1:]
	})
}
