package node

import (
	"cmp"
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/host"
	"github.com/shannon0321/jarvis/server/internal/node/harness"
	"github.com/shannon0321/jarvis/server/internal/node/sessions"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// Terminal agents that Persona starts without Claude's flags: a
// launcher the hub says runs Codex or a compatible CLI (hub.json machines[].launchers, a wrapper the login shell's list does not
// show as one). A Codex launcher the login shell lists starts through codex_start.go instead.

// typedLaunchers is list as launchers.list answers: each launcher once, with the CLI it starts (agent_type) and what the
// sessions it starts can do (harness). personaMCP (nil: none) says which start them with Persona's MCP tools of their
// own (launcherPersonaMCP).
func typedLaunchers(list []proto.Launcher, personaMCP func(proto.Launcher) bool) []proto.Launcher {
	out := make([]proto.Launcher, 0, len(list))
	seen := map[string]bool{}
	for _, l := range list {
		if seen[l.Name] {
			continue
		}
		seen[l.Name] = true
		l.AgentType = harnesspolicy.LauncherCLI(l)
		if l.Harness == nil {
			l.Harness = harnesspolicy.DescribeLauncher(l, personaMCP != nil && personaMCP(l))
		}
		out = append(out, l)
	}
	return out
}

// typedArg is text to quote on a command line that may be typed into the shell (typedstart.go), whose line editor acts
// on keys inside quotes too: its controls inert (^U or ^C would edit the line), a tab as a space (it completes the
// quoted word, closes the quote and leaves the rest to the shell), and outside the sh family (takesAssign) a line
// break as a space (csh ends the command at one, quote open or not).
func typedArg(text string, shells ...string) string {
	text = strings.ReplaceAll(inertControls(text), "\t", " ")
	if !takesAssign(startCommandShells(shells)...) {
		text = strings.NewReplacer("\r\n", " ", "\r", " ", "\n", " ").Replace(text)
	}
	return text
}

// startOtherAgent opens a new tab in ws (a new space when ""), runs the launcher there (resuming a session when
// resume is set, with the first message as its argument) and waits until the host reports an agent of that kind in
// the tab with a session id that was not running before (or the one resumed).
func (n *Node) startOtherAgent(ctx context.Context, launch host.Launcher, cwd, launcher, kind, prompt, resume, ws, tabName string, execution modelExecution) (*proto.Session, error) {
	spec := agentLaunch{Agent: kind, Launcher: launcher, Model: execution.Model}
	created, err := n.newTab(ctx, launch, cwd, ws, tabName, resume) // retire.go
	if err != nil {
		return nil, err
	}
	pane := created.Pane.String()
	// Exclude existing sessions when the normal scan has to infer a Codex rollout.
	n.mu.Lock()
	existing := make(map[string]bool, len(n.agents))
	for id := range n.agents {
		existing[id] = true
	}
	n.mu.Unlock()
	if err := n.settleShell(ctx, pane); err != nil { // the fresh shell at rest first (shellsettle.go, #2570)
		return nil, n.startTabFailed(ctx, launch, created, ws, resume, err)
	}
	// A Codex wrapper is told to herdr as Codex (hostherdr.go); a compatible CLI is herdr's to detect. The node's
	// directory in front, the assistant's environment left out (agentenv.go).
	shells := n.startPaneShells(ctx, launch, created)
	// The first message keeps its line breaks only in a start file: typed out, the line may meet csh, which runs each
	// line on its own (typedArg), and Orca does not say which shell it opened.
	argShells := shells
	if !n.typesStartFile(launch, shells...) {
		argShells = nil
	}
	command := n.launcherCommand(launcher)
	agentCommand := harness.PositionalCommand(command, resume, prompt,
		shellQuote, func(text string) string { return typedArg(text, argShells...) })
	cmd := withHerdrAgent(typedHerdrAgent(launch, kind, shells...), agentCommand)
	// Not in the agent sandbox (agentsandbox.go).
	n.notePaneStart(launcher)
	done, err := n.runAgentCommand(ctx, launch, created, ws, "", n.paneLaunch(launcher, cmd, shells...), shells...) // typedstart.go
	if err != nil {
		return nil, err
	}
	defer done()
	ticker := time.NewTicker(500 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			screen, _ := n.readPane(context.Background(), pane, "recent-unwrapped", 30)
			return nil, fmt.Errorf("wait for %s session: %w\n%s", kind, ctx.Err(), lastLines(screen, 12))
		case <-ticker.C:
		}
		if err := n.refreshHosts(ctx); err != nil {
			continue
		}
		n.mu.Lock()
		var id string
		var agent host.Agent
		for candidate, a := range n.agents {
			if a.PaneID == pane && a.Agent == kind && candidate != "" &&
				((resume == "" && !existing[candidate]) || candidate == resume) {
				id, agent = candidate, a
				break
			}
		}
		n.mu.Unlock()
		if id == "" {
			continue
		}
		state := sessions.Record{Pane: pane, Launcher: launcher, Cwd: cwd, Model: spec.Model,
			ModelEffort: spec.Effort, AppMode: spec.Mode, StartedAt: time.Now().UTC()}
		n.putAgentState(ctx, launch, id, state)
		n.bindPane(pane, id)
		session := n.sessionFor(id, agent)
		session.Agent = kind
		n.holdResume(ctx, launch, pane, id, spec)
		return session, nil
	}
}

// nativeHarness is what the node knows of the CLI kind for its own drivers (harness.Profiles), nil for one it does not
// drive.
func (n *Node) nativeHarness(kind string) *harness.Native {
	n.harnessOnce.Do(func() {
		display := map[string]harness.NativeDisplay{
			"codex": {Title: n.codexTitle, Route: n.codexRoute},
		}
		n.harnesses = map[string]*harness.Native{}
		for _, profile := range harness.Profiles() {
			n.harnesses[profile.ID] = harness.New(profile, display[profile.ID])
		}
	})
	return n.harnesses[cmp.Or(kind, "claude")]
}

const agyAgent = "agy"

// nativeHarnessID is the CLI session id runs on, "runtime" for one whose runtime brings an agent the node does not drive.
func (n *Node) nativeHarnessID(id string) string {
	if h, _, known := n.runtimes.belongs(id); h != nil || known {
		if h != nil {
			if row, ok := h.row(id); ok {
				if n.nativeHarness(row.Agent) != nil {
					return row.Agent
				}
			}
		}
		return "runtime"
	}
	if a, ok := n.agent(id); ok {
		return cmp.Or(a.Agent, "claude")
	}
	if _, ok := n.codexSource(id); ok {
		return "codex"
	}
	if n.state != nil {
		if st, ok := n.state.Get(id); ok {
			return n.agentKindOf(st.Launcher, "")
		}
	}
	return "claude"
}
