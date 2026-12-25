package launcherdiag

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os/exec"
	"testing"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// exitStatus is a run's exit status, as *exec.ExitError reports it.
type exitStatus int

func (e exitStatus) Error() string { return fmt.Sprintf("exit status %d", int(e)) }
func (e exitStatus) ExitCode() int { return int(e) }

// A failure is classed by its structured evidence: the run's own error and the codes on a refusal, never its words.
func TestOfReadsStructuredEvidence(t *testing.T) {
	notFound, failed := fmt.Errorf("check: %w", exitStatus(127)), exitStatus(1)
	for name, c := range map[string]struct {
		err  error
		want string
	}{
		"exec found no program":  {&exec.Error{Name: "work", Err: exec.ErrNotFound}, Missing},
		"its path is gone":       {fmt.Errorf("start: %w", fs.ErrNotExist), Missing},
		"the shell answered 127": {notFound, Missing},
		"another exit status":    {failed, ""},
		"the deadline":           {fmt.Errorf("check: %w", context.DeadlineExceeded), Timeout},
		"claude missing":         {&rpc.Error{Code: proto.CodeClaudeMissing, Message: "x"}, Missing},
		"launcher missing":       {&rpc.Error{Code: proto.CodeLauncherMissing, Message: "x"}, Missing},
		"not logged in":          {&rpc.Error{Code: proto.TurnErrorNotLoggedIn, Message: "x"}, Login},
		"the profile's sign-in":  {&rpc.Error{Code: proto.TurnErrorNotLoggedIn, Message: "x", Data: []byte(`{"reason":"launcher_profile_auth"}`)}, Profile},
		"another code":           {&rpc.Error{Code: "bad_request", Message: "command not found"}, ""},
		"words alone":            {errors.New("zsh: command not found: work; proxyconnect; not logged in; timed out"), ""},
	} {
		if got := Of(c.err); got != c.want {
			t.Errorf("%s: Of = %q, want %q", name, got, c.want)
		}
	}
	if OfRun(failed, true) != Timeout {
		t.Error("a run whose time ran out is a timeout whatever its status")
	}
}

// The classes no code carries name no CLI: an outdated or misrouted CLI is told by its message's form.
func TestClassNamesNoCLI(t *testing.T) {
	for text, want := range map[string]string{
		"Claude Code version 2.0.1 is no longer supported, please update": "cli_outdated",
		"Please upgrade your CLI to continue":                             "cli_outdated",
		"Bare Claude model name cannot be routed":                         "model_route",
		"upgrade codex": "",
	} {
		if got := Class(text); got != want {
			t.Errorf("%q: Class = %q, want %q", text, got, want)
		}
	}
}
