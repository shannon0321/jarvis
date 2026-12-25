package machinedeploy

import (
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
	updatingMachines interface {
		Updating(machine string) bool
	}
)

// AtStart is the note for a task whose agent of kind agent just started as session on machine, when the runner of
// that kind there takes new sessions on another build than the hub's: it warns that the task runs on the older build,
// and says when the hub's build is on its way there. Nothing is sent for a task: the computers update by their
// rollout (devices/rollout). "" when the runner is current, the session runs in no runner, or the node does not report
// its runners (nothing is told from silence).
func AtStart(devices any, machine, session, agent string, lang i18n.Lang) string {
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
	if u, ok := devices.(updatingMachines); ok && skew.ImageBehind && u.Updating(machine) {
		return i18n.T(lang, "assistant-machinedeploy.runner_behind_staged", args)
	}
	return i18n.T(lang, "assistant-machinedeploy.runner_behind", args)
}
