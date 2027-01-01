package harnesspolicy

import (
	"slices"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Family is the wire protocol Persona speaks with an engine. Every supported CLI uses one of three.
type Family string

const (
	FamilyAppServer  Family = "app_server"  // Codex's JSON-RPC app-server: codex and compatible CLIs
	FamilyACP        Family = "acp"         // the standard Agent Client Protocol: agy
	FamilyStreamJSON Family = "stream_json" // Claude Code's stream-json control protocol: claude
)

// AppServer is what one App-Server dialect supports beyond the shared protocol.
type AppServer struct {
	// Executable is the program whose app-server the dialect runs.
	Executable string
	// IdleReap: an idle app-server is stopped after idlereap's TTL and started again on the next turn.
	IdleReap bool
	// TurnPolicy: turn/start takes the turn's permission mode (sandbox and approval policy), so a session's mode can
	// change; without it the thread's own permission stays in force.
	TurnPolicy bool
	// TurnModel: turn/start names the thread's applied model on every turn.
	TurnModel bool
	// WorkerQuestions: the agent asks the owner through its answers, which are read back from completed messages.
	WorkerQuestions bool
}

// Lifecycle declares the native success signal and the quiet process endings
// that carry a verified completion into an offline session.
type Lifecycle struct {
	FinishSignal                            string
	PreserveOnQuietExit, PreserveOnIdleReap bool
}

// Engine is the single declaration of a supported CLI's harness: its protocol family, how a model change and a send
// during a turn behave, and its permission modes. The node's native profiles, its session rows, the runtimes that
// produce them and the launcher pickers all read it, so they cannot report different capabilities for one engine.
type Engine struct {
	// StartSpeeds are configurable defaults, further restricted by each model catalog.
	StartSpeeds []string
	ID          string
	Family      Family
	// ModelSwitch is when a model change takes effect (proto.ModelSwitchPolicy*).
	ModelSwitch string
	// SendWhileBusy is what a message sent during a running turn does (proto.SendWhileBusy*).
	SendWhileBusy string
	// Efforts are the reasoning efforts its sessions offer; nil: proto.EffortLevels.
	Efforts []string
	// SleepsThroughCommands: a background command that ends after the turn is told to nobody, so it brings no session back
	// (Codex); every other engine starts a turn with its result.
	SleepsThroughCommands bool
	// CompactionHook delivers Persona's recovery inside the native conversation after compaction.
	CompactionHook bool
	// LauncherSwitch is how its sessions move to another launcher (proto.LauncherSwitchPolicy*), and HandoffTarget the
	// engine a handoff continues them on; "" for none.
	LauncherSwitch, HandoffTarget string
	Permissions                   Profile
	AppServer                     AppServer
	Lifecycle                     Lifecycle
	Harness                       Harness
}

// Harness is what an engine's session rows and launchers declare whatever a row observes: the node's harness
// descriptor (node/harnesscaps) starts from it and applies the row's own capabilities.
type Harness struct {
	// Unnamed: the engine of a row outside a runtime, or of a launcher, that names no agent (one older than agent types).
	Unnamed bool
	// Sources are the row source kinds that are this engine's whatever agent the row names, and QueueSources those of
	// them whose sends during a turn queue natively (its app-server).
	Sources, QueueSources []string
	// AppLauncherSource is the launcher source of its desktop app, whose sessions have no terminal to view.
	AppLauncherSource string
	// ResumableSources are the source kinds of the rows Persona resumes ("": one of Persona's terminals).
	ResumableSources []string
	// AssistantBackend: an assistant conversation can run on it.
	AssistantBackend bool
	// PromptOptional: a session starts without a first message.
	PromptOptional bool
	// InlineFirstPrompt: the first message goes with the start, not typed into a session that is running.
	InlineFirstPrompt bool
	// EffortDisplayOnly: the effort a session reports is shown and never changed from Persona.
	EffortDisplayOnly bool
	// NativeArchive: a top-level thread is archived natively (one with a thread id, or a settled one of its terminals).
	NativeArchive bool
	// PersonaMCP: a terminal Persona starts on one of its launchers has Persona's MCP tools of its own (--mcp-config);
	// not one running off its launcher or in the desktop app.
	PersonaMCP bool
	// TerminalModes: a row that takes modes (proto.SessionCapabilities.Modes) offers every permission mode of the engine,
	// bypass only where its launcher allows it or for the assistant, and the engine's efforts when it lists none; its
	// launchers list those efforts.
	TerminalModes bool
	// UnreportedModel: one of Persona's terminals that does not say whether it takes a model change takes one.
	UnreportedModel bool
	// LauncherSendWhileBusy is what a send during a turn does in a session its launchers start (proto.SendWhileBusy*);
	// "": Persona's own queue (proto.SendWhileBusyPersonaFifo).
	LauncherSendWhileBusy string
	// MidTurnInput: an assistant conversation takes a message into its running turn, which reads it at its next step
	// (Codex's turn/steer, Antigravity's concurrent session/prompt); otherwise the message waits for the turn to end.
	MidTurnInput bool
	// NativeInputReceipt requires a granted segment input to prove application on its native thread.
	NativeInputReceipt bool
}

var engines = []Engine{
	{ID: "claude", Family: FamilyStreamJSON, ModelSwitch: proto.ModelSwitchPolicyLive,
		SendWhileBusy: proto.SendWhileBusyNativeQueue, Permissions: Claude, CompactionHook: true,
		LauncherSwitch: proto.LauncherSwitchPolicyResume, HandoffTarget: "codex",
		Lifecycle: Lifecycle{FinishSignal: "success", PreserveOnQuietExit: true, PreserveOnIdleReap: true},
		Harness: Harness{Unnamed: true, ResumableSources: []string{""}, AssistantBackend: true, PromptOptional: true,
			PersonaMCP: true, TerminalModes: true, UnreportedModel: true}},
	{ID: "codex", Family: FamilyAppServer, StartSpeeds: proto.Speeds, ModelSwitch: proto.ModelSwitchPolicyNextTurn,
		SendWhileBusy: proto.SendWhileBusyNativeQueue, Permissions: Codex, Efforts: proto.CodexEffortLevels, SleepsThroughCommands: true,
		LauncherSwitch: proto.LauncherSwitchPolicyHandoff, HandoffTarget: "claude",
		AppServer: AppServer{Executable: "codex", IdleReap: true, TurnPolicy: true, TurnModel: true, WorkerQuestions: true},
		Lifecycle: Lifecycle{FinishSignal: "completed", PreserveOnQuietExit: true, PreserveOnIdleReap: true},
		Harness: Harness{Sources: []string{"codex_app_server", "codex_history"}, QueueSources: []string{"codex_app_server"},
			AppLauncherSource: "codex_app", ResumableSources: []string{"", "codex_history"}, AssistantBackend: true,
			PromptOptional: true, InlineFirstPrompt: true, NativeArchive: true, NativeInputReceipt: true,
			LauncherSendWhileBusy: proto.SendWhileBusyNativeQueue, MidTurnInput: true}},
	{ID: "agy", Family: FamilyACP, ModelSwitch: proto.ModelSwitchPolicyNextTurn,
		SendWhileBusy: proto.SendWhileBusyNativeQueue, Permissions: Agy, // a model may list "minimal" besides the usual efforts
		Lifecycle: Lifecycle{FinishSignal: "end_turn"},
		Harness: Harness{ResumableSources: []string{""}, InlineFirstPrompt: true, EffortDisplayOnly: true,
			LauncherSendWhileBusy: proto.SendWhileBusyNativeQueue, MidTurnInput: true}},
}

// EngineOf is the declaration of engine id; ok is false for an engine Persona does not ship (a runtime's own agent).
func EngineOf(id string) (e Engine, ok bool) {
	for _, e := range engines {
		if e.ID == id {
			return e, true
		}
	}
	return Engine{}, false
}

// RequiresNativeInputReceipt resolves the registered execution identity, including runtime aliases.
func RequiresNativeInputReceipt(identity string) bool {
	engine, _ := EngineOf(proto.AssistantEngineKind(identity))
	return engine.Harness.NativeInputReceipt
}

// EngineOfSource is the engine whose rows have source kind source (Harness.Sources); ok is false for any other.
func EngineOfSource(source string) (e Engine, ok bool) {
	for _, e := range engines {
		if source != "" && slices.Contains(e.Harness.Sources, source) {
			return e, true
		}
	}
	return Engine{}, false
}

// UnnamedEngine is the engine of a row or launcher that names none (Harness.Unnamed).
func UnnamedEngine() (e Engine, ok bool) {
	for _, e := range engines {
		if e.Harness.Unnamed {
			return e, true
		}
	}
	return Engine{}, false
}

// AppLauncherSource says whether source is the launcher source of an engine's desktop app (Harness.AppLauncherSource).
func AppLauncherSource(source string) bool {
	return source != "" && slices.ContainsFunc(engines, func(e Engine) bool { return e.Harness.AppLauncherSource == source })
}

// EffortLevels are the reasoning efforts the engine's sessions offer: Efforts, else proto.EffortLevels. A copy.
func (e Engine) EffortLevels() []string {
	if e.Efforts != nil {
		return slices.Clone(e.Efforts)
	}
	return slices.Clone(proto.EffortLevels)
}

// EnginesOf are the engines of protocol family f, in declaration order.
func EnginesOf(f Family) []Engine {
	var out []Engine
	for _, e := range engines {
		if e.Family == f {
			out = append(out, e)
		}
	}
	return out
}

// EngineIDs are the IDs of all registered native CLI engines in declaration order.
func EngineIDs() []string {
	out := make([]string, len(engines))
	for i, e := range engines {
		out[i] = e.ID
	}
	return out
}

// ModelSwitchOf is when a model change takes effect on engine id: its declaration, else live (a runtime that offers a
// model switch applies it as it says).
func ModelSwitchOf(id string) string {
	if e, ok := EngineOf(id); ok {
		return e.ModelSwitch
	}
	return proto.ModelSwitchPolicyLive
}
