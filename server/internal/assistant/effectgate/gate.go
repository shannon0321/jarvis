package effectgate

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"

	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The phases a planned task may declare. A verify task checks and reports: it may run commands, tests and probes and
// write scratch files, but performs no irreversible action, and its permission mode is the launcher's usual one (a
// read-only task is a separate request); one that declares effects would take them on its own check (Admit). An
// effect task performs the irreversible action once its verify task was accepted.
const (
	PhaseVerify = "verify"
	PhaseEffect = "effect"
)

// Grants says whether an owner's standing authorization covers action for the directory cwd on machine: the owner's
// recorded escape from the split shape, which no tool argument of the caller can stand in for.
type Grants interface {
	Covers(ctx context.Context, machine, cwd, action string) bool
}

// Assignments tells the gate what a session works on: the to-do it serves and that to-do's planned task.
type Assignments interface {
	Assignment(ctx context.Context, machine, session string) (Assignment, bool)
}

// Assignment is a session's work as the gate needs it. Supervised: the to-do has a supervisor. Phase: its planned
// task's phase ("" when it has none, or was not planned). Blockers: an effect task's prerequisites review has not
// accepted at this moment. Cwd: the directory the session runs in.
type Assignment struct {
	TodoID     string
	Supervised bool
	Phase      string
	Blockers   []string
	Cwd        string
}

// Dependencies are what the gate asks its caller.
type Dependencies struct {
	Grants      Grants
	Assignments Assignments
}

// Gate applies the split between verification and effect.
type Gate struct{ deps Dependencies }

// New makes a gate over deps.
func New(deps Dependencies) *Gate { return &Gate{deps: deps} }

// Task is a planned task as admission reads it: where it runs, its declared phase and effects (the irreversible
// actions it may take, IsEffect), its prerequisites (After), whether its root gates them on acceptance (Gated) and
// whether review accepted all of them (Accepted).
type Task struct {
	Machine, Cwd    string
	Phase           string
	Effects         []string
	Gated, Accepted bool
	After           []string
}

// Admit refuses a task that is not in the split shape, with an error that explains the shape:
//   - an effect task without a prerequisite, or whose prerequisites review has not accepted while no root gates them;
//   - a verify task that declares effects: it would take them on the outcome of its own check ("merge if it passes"),
//     unless an owner's standing authorization covers every one of them where it runs.
//
// A task without a phase takes its declared effects as asked, on no check of its own. What a task says in words is
// its worker's to read: the command boundary (Decide) holds a verify task to checking.
func (g *Gate) Admit(ctx context.Context, t Task) error {
	refuse := func(kind string, actions []string) error {
		return proto.RefuseWork(proto.WorkErrorInvalidArguments, errors.New(prompts.RenderEffectSplit(prompts.EffectSplit{Kind: kind, Actions: actions})))
	}
	switch t.Phase {
	case PhaseVerify:
		if len(t.Effects) > 0 && !g.covered(ctx, t.Machine, t.Cwd, t.Effects) {
			return refuse("mixed", t.Effects)
		}
	case PhaseEffect:
		if len(t.After) == 0 || !t.Gated && !t.Accepted {
			return refuse("effect_ungated", nil)
		}
	}
	return nil
}

func (g *Gate) covered(ctx context.Context, machine, cwd string, actions []string) bool {
	if g.deps.Grants == nil || machine == "" || cwd == "" {
		return false
	}
	for _, a := range actions {
		if !g.deps.Grants.Covers(ctx, machine, cwd, a) {
			return false
		}
	}
	return true
}

// GrantCovers: a standing grant with actions and reversible covers action. A deploy to production, like the other
// actions that cannot be taken back, needs the owner to have called the grant reversible, as a card answered by a
// grant does.
func GrantCovers(actions []string, reversible bool, action string) bool {
	if !slices.Contains(actions, action) {
		return false
	}
	return reversible || !slices.Contains([]string{DeployProduction, Send, Delete, Spend}, action)
}

// Check is one effect command a session is about to run: the action of its configured effect command.
type Check struct {
	Machine, Session, Action string
}

// Decide answers whether the session may run the effect command now. A session that works on no supervised to-do is
// not this gate's. A supervised to-do's session may when its task is an effect task whose prerequisites review has
// all accepted at this moment, or when the owner's standing authorization covers the action where it runs. Otherwise
// it is refused with what must be accepted first.
func (g *Gate) Decide(ctx context.Context, c Check) proto.EffectVerdict {
	allow := proto.EffectVerdict{Allow: true}
	if g.deps.Assignments == nil {
		return allow
	}
	a, ok := g.deps.Assignments.Assignment(ctx, c.Machine, c.Session)
	if !ok || !a.Supervised {
		return allow
	}
	if a.Phase == PhaseEffect && len(a.Blockers) == 0 || g.covered(ctx, c.Machine, a.Cwd, []string{c.Action}) {
		return allow
	}
	reason := prompts.RenderEffectRefused(prompts.EffectRefused{Action: c.Action, Todo: a.TodoID, Effect: a.Phase == PhaseEffect, Blockers: a.Blockers})
	return proto.EffectVerdict{Reason: reason}
}

// Names is the action of the first configured command whose words, by their base names, all appear in command in order;
// "" for none. It is for a caller that takes no effect at all, so a command that only might run one counts.
func Names(command string, configured []proto.EffectCommand) string {
	for _, c := range configured {
		words := c.Words
		for _, field := range strings.Fields(command) {
			if len(words) > 0 && strings.Contains(field, filepath.Base(words[0])) {
				words = words[1:]
			}
		}
		if len(c.Words) > 0 && len(words) == 0 {
			return c.Action
		}
	}
	return ""
}

// Listed is the configured effect commands as a node gets them: without any broker's credentials.
func Listed(commands []proto.EffectCommand) proto.EffectCommands {
	out := proto.EffectCommands{Commands: []proto.EffectCommand{}}
	for _, c := range commands {
		c.Broker = nil
		out.Commands = append(out.Commands, c)
	}
	return out
}

// Answer decides a node's check of one effect command for session on machine against the configured commands. A
// command no longer configured is no longer gated. An allowed command configured with a broker gets its credential
// with the allow, and only then.
func (g *Gate) Answer(ctx context.Context, machine string, c proto.EffectCheck, commands []proto.EffectCommand) proto.EffectVerdict {
	i := slices.IndexFunc(commands, func(cmd proto.EffectCommand) bool {
		return cmd.Action == c.Action && slices.Equal(cmd.Words, c.Words)
	})
	if i < 0 {
		return proto.EffectVerdict{Allow: true}
	}
	v := g.Decide(ctx, Check{Machine: machine, Session: c.SessionID, Action: c.Action})
	if v.Allow {
		v.Broker = commands[i].Broker
	}
	return v
}
