package machinedeploy

import (
	"context"
	"time"

	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// The devices manager as a task start reads it: its machines' runners against the hub's build, a started session's
// row, and the update it makes by itself.
type (
	runnerSkews interface {
		RunnerSkew(machine string) *proto.RunnerSkew
	}
	sessionRows interface {
		Session(machine, session string) (proto.Session, bool)
	}
	runnerBuildStager interface {
		StageRunnerBuild(ctx context.Context, machine string) bool
	}
)

// stageWithin bounds staging the hub's build for a task that started: it is the manager's automatic update, which
// returns once the transfer is under way.
const stageWithin = 30 * time.Second

// AtStart is the note for a task whose agent of kind agent just started as session on machine, when the runner of
// that kind there takes new sessions on another build than the hub's: when the machine's installed build is behind as
// well and the manager stages the hub's build there (devices StageRunnerBuild: the automatic update, so the node
// update setting holds), it says so; otherwise it warns that the task runs on the older build. "" when the runner is
// current, the session runs in no runner, or the node does not report its runners (nothing is told from silence).
func AtStart(ctx context.Context, devices any, machine, session, agent string, lang i18n.Lang) string {
	skews, ok := devices.(runnerSkews)
	if !ok || machine == "" || agent == "" {
		return ""
	}
	skew := skews.RunnerSkew(machine)
	runner, behind := skew.BehindKind(agent)
	if !behind {
		return ""
	}
	if rows, ok := devices.(sessionRows); ok {
		if row, listed := rows.Session(machine, session); listed && !row.RunnerDriven {
			return "" // a terminal Agent or the host's own companion: no runner runs it
		}
	}
	args := i18n.Args{"kind": runner.Kind, "runner": runner.Gen, "hub": skew.Target}
	if stager, ok := devices.(runnerBuildStager); ok && skew.ImageBehind {
		stage, cancel := context.WithTimeout(context.WithoutCancel(ctx), stageWithin)
		staged := stager.StageRunnerBuild(stage, machine)
		cancel()
		if staged {
			return i18n.T(lang, "assistant-machinedeploy.runner_behind_staged", args)
		}
	}
	return i18n.T(lang, "assistant-machinedeploy.runner_behind", args)
}
