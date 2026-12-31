// Package harnesspolicy holds native CLI permission mappings and context limits.
package harnesspolicy

import (
	"slices"

	"github.com/shannon0321/jarvis/server/internal/proto"
)

// ModeReadOnly is for unattended starts. It is not an interactive plan or
// a choice in the owner's permission picker.
const ModeReadOnly = "readOnly"

type Mode struct {
	Args           []string
	ApprovalPolicy string
	Sandbox        string
	TurnSandbox    string
}

type Profile struct {
	Modes map[string]Mode
	Live  bool
}

func (p Profile) DefaultMode() string {
	if _, ok := p.Modes[proto.ModeBypass]; ok {
		return proto.ModeBypass
	}
	return ""
}

func (p Profile) Supported() []string {
	var modes []string
	for _, name := range proto.PermissionModes {
		if _, ok := p.Modes[name]; ok {
			modes = append(modes, name)
		}
	}
	return modes
}

func (p Profile) Args(mode string) []string { return slices.Clone(p.Modes[mode].Args) }

func (p Profile) Describe(c *proto.HarnessCapabilities) {
	c.DefaultPermissionMode, c.SupportedPermissionModes = p.DefaultMode(), p.Supported()
	c.LivePermissionSwitch = proto.Bool(p.Live)
}

var Claude = Profile{Live: true, Modes: map[string]Mode{
	proto.ModeDefault: {Args: []string{"--permission-mode", proto.ModeDefault}},
	proto.ModePlan:    {Args: []string{"--permission-mode", proto.ModePlan}},
	proto.ModeBypass:  {Args: []string{"--permission-mode", proto.ModeBypass}},
	"acceptEdits":     {Args: []string{"--permission-mode", "acceptEdits"}},
	"auto":            {Args: []string{"--permission-mode", "auto"}},
}}

var Codex = Profile{Live: true, Modes: map[string]Mode{
	proto.ModeDefault: {Args: []string{"-s", "workspace-write", "-a", "untrusted"}, ApprovalPolicy: "untrusted", Sandbox: "workspace-write", TurnSandbox: "workspaceWrite"},
	"acceptEdits":     {Args: []string{"-s", "workspace-write", "-a", "untrusted"}, ApprovalPolicy: "untrusted", Sandbox: "workspace-write", TurnSandbox: "workspaceWrite"},
	"auto":            {Args: []string{"-s", "workspace-write", "-a", "on-request"}, ApprovalPolicy: "on-request", Sandbox: "workspace-write", TurnSandbox: "workspaceWrite"},
	proto.ModePlan:    {Args: []string{"-s", "read-only", "-a", "untrusted"}, ApprovalPolicy: "untrusted", Sandbox: "read-only", TurnSandbox: "readOnly"},
	ModeReadOnly:      {ApprovalPolicy: "never", Sandbox: "read-only", TurnSandbox: "readOnly"},
	proto.ModeBypass:  {Args: []string{"-s", "danger-full-access", "-a", "never"}, ApprovalPolicy: "never", Sandbox: "danger-full-access", TurnSandbox: "dangerFullAccess"},
}}

var Agy = Profile{Live: true, Modes: map[string]Mode{
	proto.ModeDefault: {},
	proto.ModePlan:    {},
	proto.ModeBypass:  {Args: []string{"--dangerously-skip-permissions"}},
}}

// ClaudeTaskWorkerArgs denies model-initiated plan mode on a worker started in bypass mode.
func ClaudeTaskWorkerArgs(mode string, taskWorker bool) []string {
	if taskWorker && mode == proto.ModeBypass {
		return []string{"--disallowedTools", "EnterPlanMode"}
	}
	return nil
}
