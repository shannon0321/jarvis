package assistant

import (
	"context"
	"encoding/json"
	"slices"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// A conversation keeps the agent it started on: Claude Code can't resume a Codex thread, nor Codex a Claude transcript
// (node/assistant_agent.go assistantResumeLauncher). A launcher of the other kind picked for a message in an existing
// conversation is refused here, saying so, instead of the node quietly running the message on the conversation's own
// launcher while the app shows the pick (#4662). The Main chat setting, which nobody picked for this message, still
// gives way on the node.

// launcherOtherKind refuses a pick of another agent kind; the app gets 409 launcher_other_kind with the kinds.
type launcherOtherKind struct {
	conversationAgent, launcher, launcherAgent string
}

func (e *launcherOtherKind) message() error {
	return i18n.Err("assistant-start.launcher_other_kind", i18n.Args{
		"launcher": e.launcher, "launcher_agent": harnessName(e.launcherAgent), "conversation_agent": harnessName(e.conversationAgent),
	})
}

func (e *launcherOtherKind) Error() string { return e.message().Error() }

// rpcError is the refusal as the hub passes it on (apierr.Call: 409, data flattened into the body).
func (e *launcherOtherKind) rpcError(l i18n.Lang) *rpc.Error {
	data, _ := json.Marshal(map[string]string{
		"conversation_agent": e.conversationAgent, "launcher": e.launcher, "launcher_agent": e.launcherAgent, "delivered": "none",
	})
	return &rpc.Error{Code: assistantwire.CodeLauncherOtherKind, Message: i18n.Localize(e.message(), l), Data: data}
}

// assistantKind is the conversation kind an agent name stands for, or "" when unknown,
// as the node tells a conversation's kind.
func assistantKind(agent string) string {
	switch agent {
	case "claude", "codex", "agy", "pi", "opencode", "omp", "dsh", "grok", "gemini", "qwen", "kimi", "droid", "cursor":
		return agent
	}
	return ""
}

// otherKindPick refuses launcher, picked for a message to conversation sid on machine, when it runs the other agent
// kind. Anything unknown (a conversation the machine doesn't list or a launcher list that didn't come) lets
// the message go as before: nothing is refused on a guess.
func (s *Service) otherKindPick(ctx context.Context, machine, sid, launcher string) error {
	c, known := s.session(ctx, machine, sid)
	conv := assistantKind(c.Agent)
	if !known {
		return nil
	}
	if conv == "" {
		if c.SourceKind == proto.SourceRuntime {
			return s.logicalAdapterPick(ctx, machine, c, launcher)
		}
		return nil
	}
	machine = s.logicalExecutionMachine(ctx, machine, sid)
	var cli string
	if proto.IsExternalLauncher(launcher) {
		var err error
		if cli, err = s.externalLauncherAgent(ctx, machine, launcher); err != nil {
			return err
		}
	} else {
		cli = s.launcherCLI(ctx, machine, launcher)
	}
	// A runtime must attest its connection even when its display kind is unknown. Native aliases still retain the
	// no-guessing behavior.
	if picked := assistantKind(cli); picked != "" && picked != conv {
		return &launcherOtherKind{conversationAgent: conv, launcher: launcher, launcherAgent: picked}
	}
	return s.logicalAdapterPick(ctx, machine, c, launcher)
}

// ---- the CLI a launcher starts ----
//
// Which CLI a launcher starts, and what its sessions can do, is its computer's to say (launchers.list: agent_type and
// harness). This is the manager's one reading of both: a computer's list names each launcher's CLI from the moment it
// is decoded (launcherList), a launcher that list leaves out can do what the computer's own of the same CLI can
// (likeItsCLI), and one known by name only is looked up here (launcherCLI). Nothing else works a CLI out.

// launcherList is a computer's launchers as its node listed them, now or when last seen: each with the CLI it starts
// (AgentType) and its source's current name, whatever the age of the node.
type launcherList []proto.Launcher

func (l *launcherList) UnmarshalJSON(raw []byte) error {
	if err := json.Unmarshal(raw, (*[]proto.Launcher)(l)); err != nil {
		return err
	}
	for i := range *l {
		row := &(*l)[i]
		row.Source, row.AgentType = proto.CanonicalLauncherSource(row.Source), harnesspolicy.LauncherCLI(*row)
	}
	return nil
}

// likeItsCLI is l, a launcher its computer's list leaves out (a provider kept in Persona, plain claude, a wrapper only
// hub.json names) or gives another CLI than hub.json, with what its sessions can do. They run the CLI l names on that
// computer, so what the computer says of its own launcher of that CLI in listed goes for them: nothing where it lists
// none, or where the node came before the descriptor.
func likeItsCLI(l proto.Launcher, listed []proto.Launcher) proto.Launcher {
	var own proto.Launcher
	if i := slices.IndexFunc(listed, func(o proto.Launcher) bool {
		return o.AgentType == l.AgentType && !proto.IsExternalLauncher(o.Name) && !harnesspolicy.AppLauncherSource(o.Source) &&
			(!runtimeSource(o.Source) || o.Source == o.AgentType)
	}); i >= 0 {
		own = listed[i]
	}
	l.Harness, l.PermissionModes, l.PromptOptional, l.RunHere, l.Assistant =
		own.Harness, own.PermissionModes, own.PromptOptional, own.RunHere, own.Assistant
	return l
}

// launcherCLI is the CLI launcher name starts on machine now (claude, codex, agy or a runtime's own agent), "" when
// nothing says: what is known without asking (namedCLI), else its row in the list that the computer answers with. An alias
// can be rewritten to run another CLI at any time, so the list last kept is no answer for a message or a start.
func (s *Service) launcherCLI(ctx context.Context, machine, name string) string {
	if cli := s.namedCLI(ctx, machine, name); cli != "" {
		return cli
	}
	cctx, cancel := context.WithTimeout(withUnhidden(ctx, name), 10*time.Second)
	defer cancel()
	list, _ := s.pickerLaunchers(cctx, machine)
	l, _ := launcherNamed(list, name)
	return l.AgentType
}

// launcherCLISeen is launcherCLI for what must not wait for a computer, or outlives the launcher's row there: by the list
// it was last seen with.
func (s *Service) launcherCLISeen(ctx context.Context, machine, name string) string {
	if cli := s.namedCLI(ctx, machine, name); cli != "" {
		return cli
	}
	l, _ := launcherNamed(s.lastSeenList(ctx, machine), name)
	return l.AgentType
}

// namedCLI is what needs no list: a provider kept in Persona, hub.json's word for the launcher there, a CLI's own name.
func (s *Service) namedCLI(ctx context.Context, machine, name string) string {
	if proto.IsExternalLauncher(name) {
		agent, _ := s.externalLauncherAgent(ctx, machine, name)
		return agent
	}
	if m, ok := s.managedNamed(ctx, name); ok {
		return m.AgentType()
	}
	if l, ok := s.configuredLauncher(ctx, machine, name); ok && l.AgentType != "" {
		return l.AgentType
	}
	e, _ := harnesspolicy.EngineOf(name)
	return e.ID
}

// launcherViewNamed is launcher name as Settings › Model providers lists it, all computers' together; a zero view when
// none has it.
func (s *Service) launcherViewNamed(ctx context.Context, name string) LauncherView {
	for _, v := range s.launcherViews(ctx) {
		if v.Name == name {
			return v
		}
	}
	return LauncherView{}
}

// launcherRow is launcher name on machine, hidden from the pickers or not: a provider kept in Persona that may run
// there (a direct API one too, which no list has), else its row in the computer's list as last seen, else, for one the
// computer has gained since, in the list it has now.
func (s *Service) launcherRow(ctx context.Context, machine, name string) (proto.Launcher, bool) {
	if name == "" || machine == "" {
		return proto.Launcher{}, false
	}
	ctx = withUnhidden(ctx, name)
	seen := s.lastSeenList(ctx, machine)
	if m, ok := s.managedNamed(ctx, name); ok && s.usableOnAsking(ctx, m, machine, false) {
		return s.pickerLaunchersFrom(ctx, machine, []proto.Launcher{likeItsCLI(m.Launcher(), seen)})[0], true
	}
	l, ok := launcherNamed(s.pickerLaunchersSeen(ctx, machine, seen, false), name)
	if _, listed := launcherNamed(seen, name); ok && (listed || name == "claude") {
		return l, true
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if live, err := s.pickerLaunchers(cctx, machine); err == nil {
		if l, ok := launcherNamed(live, name); ok {
			return l, true
		}
	}
	return l, ok // a wrapper only hub.json names
}

// lastSeenList is machine's own launchers by the last list the hub saw there (zshrcLaunchersLastSeen), asking no node;
// nil when it saw none.
func (s *Service) lastSeenList(ctx context.Context, machine string) launcherList {
	seen, _ := s.zshrcLaunchersLastSeen(ctx)
	for _, z := range seen {
		if z.MachineID == machine {
			return z.Launchers
		}
	}
	return nil
}

// lastSeenLaunchers is lastSeenList as pickerLaunchers lists it: what a slow or busy computer can start, and for what
// must not wait. Without it a Claude wrapper such as a relay script counted as an unknown agent: its task fell back to
// the computer's default mode, and when that read timed out too, to "default", so the Agent stopped on its first Bash
// approval. Nil when no list was seen: nothing is guessed.
func (s *Service) lastSeenLaunchers(ctx context.Context, machine string) []proto.Launcher {
	list := s.lastSeenList(ctx, machine)
	if list == nil {
		return nil
	}
	return s.pickerLaunchersSeen(ctx, machine, list, false)
}
