package launcherbind

import (
	"context"
	"slices"

	"github.com/shannon0321/jarvis/server/internal/extension/sandbox"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// ClaudeDeps injects Claude-specific profile hygiene from the node composition root.
type ClaudeDeps struct {
	ResolveBinary     func(home string, systemDirs []string) (string, error)
	Environment       func(l proto.ManagedLauncher) []string
	ClearEnvironment  func(l proto.ManagedLauncher) []string
	SandboxInnerCheck func(argv, env []string, cwd, home string) *sandbox.StatusReason
}

type claudeBinder struct {
	deps ClaudeDeps
}

func newClaudeBinder(deps ClaudeDeps) RuntimeBinder {
	return claudeBinder{deps: deps}
}

func (claudeBinder) HarnessID() string { return "claude" }

func (b claudeBinder) ResolveBinary(home string, systemDirs []string) (string, error) {
	if b.deps.ResolveBinary != nil {
		return b.deps.ResolveBinary(home, systemDirs)
	}
	return "claude", nil
}

func (claudeBinder) DetectOwnService(ctx context.Context, probe OwnServiceProbe) proto.OwnServiceState {
	st := proto.OwnServiceState{Agent: "claude"}
	if probe == nil {
		return st
	}
	if probe.HasUserLauncher(ctx, "claude") {
		st.Known, st.Own, st.Via = true, true, "launcher"
		return st
	}
	auth, err := probe.ClaudeAuthStatus(ctx)
	switch {
	case err != nil:
	case auth.State == proto.ClaudeLoggedIn:
		st.Known, st.Own, st.Via = true, true, "login"
		if auth.KeySource != "" {
			st.Via = "api_key"
		}
	case auth.State == proto.ClaudeNotLoggedIn:
		st.Known = true
	}
	return st
}

func (b claudeBinder) Environment(bundle proto.LaunchBundle) ([]string, []string) {
	l := ToManagedLauncher(bundle)
	var env, clear []string
	if b.deps.Environment != nil {
		env = b.deps.Environment(l)
	}
	if b.deps.ClearEnvironment != nil {
		clear = b.deps.ClearEnvironment(l)
	}
	return env, clear
}

func (claudeBinder) BuildArgv(bundle proto.LaunchBundle, bc BindContext, _ []string, resolvedEffort string) []string {
	cleanRespArgs := slices.Clone(bundle.Args)
	if hasFlagBeforeDashDash(bc.CallerArgs, "-m", "--model") {
		cleanRespArgs = withoutModelArgs(cleanRespArgs)
	}
	hasEffort := hasFlagBeforeDashDash(bc.CallerArgs, "--effort") || hasFlagBeforeDashDash(cleanRespArgs, "--effort")
	argv := append([]string{"claude"}, cleanRespArgs...)
	if resolvedEffort != "" && !hasEffort {
		argv = append(argv, "--effort", resolvedEffort)
	}
	return append(argv, bc.CallerArgs...)
}

func (claudeBinder) Overlays(proto.LaunchBundle) (map[string]any, []OverlayFile) {
	return nil, nil
}

func (b claudeBinder) SandboxInnerCheck(argv, env []string, cwd, home string) *sandbox.StatusReason {
	if b.deps.SandboxInnerCheck != nil {
		return b.deps.SandboxInnerCheck(argv, env, cwd, home)
	}
	return nil
}
