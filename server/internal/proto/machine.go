package proto

import (
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/nodeproto"
)

// UltracodeStart identifies the terminal agent that accepts the switch at launch.
// Agent is empty when the node routes its starts through a structured companion.
// Requires is set only when the installed version is known to be too old.
type UltracodeStart struct {
	Agent    string `json:"agent"`
	Requires string `json:"requires,omitempty"`
}

type Machine struct {
	ID string `json:"id"`
	// Manager is the manager it belongs to; the hub stamps it on what it sends the apps.
	Manager string `json:"manager,omitempty"`
	Name    string `json:"name"`
	Kind    string `json:"kind"` // local | ssh | tailcat | link
	Icon    string `json:"icon"` // server | laptop | desktop
	SSHHost string `json:"ssh_host,omitempty"`
	Online  bool   `json:"online"`
	Error   string `json:"error,omitempty"`
	// ErrorCode is what Error is about, for a client's own words: node_service_down,
	// link_offline, never_connected, node_outdated; "" none of them. An unknown one shows Error.
	ErrorCode string `json:"error_code,omitempty"`
	// Trust: pending while the user has not confirmed the computer is theirs (POST …/confirm); "" is confirmed.
	Trust         string    `json:"trust,omitempty"`
	Hostname      string    `json:"hostname,omitempty"`
	OS            string    `json:"os,omitempty"`
	Arch          string    `json:"arch,omitempty"`
	Home          string    `json:"home,omitempty"`
	HerdrVersion  string    `json:"herdr_version,omitempty"`
	ClaudeVersion string    `json:"claude_version,omitempty"`
	LastSeen      time.Time `json:"last_seen,omitempty"`
	// The terminal adapter reports its decision alongside ClaudeVersion.
	UltracodeStart *UltracodeStart `json:"ultracode_start,omitempty"`
	// NodeVersion is the machine's personad build. NodeMismatch: the hub offers to redeploy the node, because it runs
	// another build than the hub's (deploy.sh missed it, or it was installed on its own) or because its manager cannot
	// drive it (NodeIncompatible). Another build alone is an upgrade offer, not a fault: whether the node can be used
	// is decided by its protocol and capabilities (AGENTS/protocol/protocol.md "Node handshake").
	NodeVersion  string `json:"node_version,omitempty"`
	NodeMismatch bool   `json:"node_mismatch,omitempty"`
	// NodeProtocol is the node protocol the node announced (0: from before the handshake). NodeIncompatible is a
	// code when its manager cannot drive it (it then refuses everything but updating it): node_protocol_old (an older
	// protocol, or a required capability missing: update the node) or node_protocol_new (it needs a newer manager).
	NodeProtocol     int    `json:"node_protocol,omitempty"`
	NodeIncompatible string `json:"node_incompatible,omitempty"`
	// Deploying: the hub is installing its own node build there (POST …/deploy); DeployError: why the last one failed.
	Deploying   bool   `json:"deploying,omitempty"`
	DeployError string `json:"deploy_error,omitempty"`
	// CanDeploy is explicit so clients can distinguish an older hub without capability reporting.
	CanDeploy    *bool  `json:"can_deploy,omitempty"`
	CanCreateDir bool   `json:"can_create_dir,omitempty"`
	DeployReason string `json:"deploy_reason,omitempty"`
	// DeployNoPackage: the node itself could be updated from here, and what stops it is the hub's side: no node build it
	// can send for its platform now (none, or the release site cannot be reached; DeployReason says which): not a node
	// to reinstall (#10566).
	DeployNoPackage    bool   `json:"deploy_no_package,omitempty"`
	DeployPhase        string `json:"deploy_phase,omitempty"`
	DeployActiveAgents *int   `json:"deploy_active_agents,omitempty"`
	// LinkSwitch: switching this ssh computer to Persona Link (#10662).
	// Set by a manager that can, for each ssh computer it connects itself and for a little while after a switch ended;
	// nil from an older manager (the apps then offer nothing).
	LinkSwitch *MachineLinkSwitch `json:"link_switch,omitempty"`
	// System: OS and hardware, from the node's last connection (kept across hub restarts).
	System *System `json:"system,omitempty"`
	// Link: kind link, while the computer's persona-link is connected.
	Link *MachineLink `json:"link,omitempty"`
	// Transport is how the hub reaches it now: local | ssh | tailcat | link (empty while offline); Tailcat: it can be
	// reached over tailcat (an address is set); TailcatPath, over tailcat: direct (NAT traversal worked) | relay.
	Transport   string `json:"transport,omitempty"`
	Tailcat     bool   `json:"tailcat,omitempty"`
	TailcatPath string `json:"tailcat_path,omitempty"`
	// Engines is herdr as the node found it on the machine (one entry; empty while offline): the capability check shows
	// it, and says so when herdr is missing. AGENTS/protocol/protocol.md "Engine".
	Engines []Engine `json:"engines"`
	// Computer: operating it through Cua Driver, while the plugin cua is on and it is a Mac (Computer).
	Computer *Computer `json:"computer,omitempty"`
	// Browser: its ego lite, while the plugin ego is on and it is a Mac (Browser).
	Browser *Browser `json:"browser,omitempty"`
	// Clipboard: sharing its clipboard with the phone (#3064). Always set by a manager that
	// knows the feature; nil from an older one.
	Clipboard *MachineClipboard `json:"clipboard,omitempty"`
	// ClaudePlugin: the Persona plugin for Claude Code on it, as its node last said (docs/operations/link.md "Claude
	// Code plugin"); nil from an older node or one that has not checked.
	ClaudePlugin *ClaudePlugin `json:"claude_plugin,omitempty"`
	// Hub mesh: the hub that connects to this machine (its owner), its name, the machine's own id
	// (~/.persona/machine-uid, empty for an old node or one never reached) and how the hub the client talks to gets
	// there. A hub without peers fills them in for its own machines too.
	HubID      string        `json:"hub_id,omitempty"`
	HubName    string        `json:"hub_name,omitempty"`
	MachineUID string        `json:"machine_uid,omitempty"`
	Route      *MachineRoute `json:"route,omitempty"`
	// Paths: every way the center has to this computer, when there is more than one or it
	// is a member hub's; the machine detail and the admin page show them.
	Paths []MachinePath `json:"paths,omitempty"`
}

// MachineRoute is how the center reaches a machine now: via one of its own ways (local |
// service | link | ssh | tailcat, hops 0) or through a member hub (hub, hops 1); RTTMS is the node's round trip
// when it was measured.
type MachineRoute struct {
	Via   string `json:"via"`
	Hops  int    `json:"hops"`
	RTTMS *int   `json:"rtt_ms,omitempty"`
}

// MachinePath is one way to a machine: how, through which hub (the center itself for its own), whether it can be used
// now, its last round trip, and whether it is the one in use.
type MachinePath struct {
	Via    string `json:"via"`
	HubID  string `json:"hub_id"`
	OK     bool   `json:"ok"`
	RTTMS  int    `json:"rtt_ms,omitempty"`
	Active bool   `json:"active,omitempty"`
}

// MachineLinkSwitch is where switching an ssh computer to Persona Link stands. Available: a switch can start now;
// otherwise Reason says why not (a LinkSwitchReason* code, the apps' own words). Phase is the current or last switch's
// (LinkSwitchPhase*, "" none); a failed one says why in Error (a code) and RollbackUnconfirmed when the computer could
// not be shown to be back on ssh as before.
type MachineLinkSwitch struct {
	Available           bool      `json:"available"`
	Reason              string    `json:"reason,omitempty"`
	Phase               string    `json:"phase,omitempty"`
	Error               string    `json:"error,omitempty"`
	RollbackUnconfirmed bool      `json:"rollback_unconfirmed,omitempty"`
	At                  time.Time `json:"at,omitzero"` // when Phase last changed
}

// MachineLinkSwitch phases, in order; a switch ends succeeded or failed.
const (
	LinkSwitchPhaseChecking    = "checking"     // looking at the computer over ssh, nothing changed yet
	LinkSwitchPhaseInstalling  = "installing"   // sending Persona Link, switching the connection, installing and pairing
	LinkSwitchPhaseConnecting  = "connecting"   // waiting for the computer to connect through Persona Link
	LinkSwitchPhaseRollingBack = "rolling_back" // undoing what this switch did, back to ssh
	LinkSwitchPhaseSucceeded   = "succeeded"
	LinkSwitchPhaseFailed      = "failed"
)

// MachineLinkSwitch reasons (why not available) and errors (why a switch failed). The apps say each in their own
// words; an unknown one is LinkSwitchReasonUnknown's.
const (
	LinkSwitchReasonOffline         = "offline"          // the computer is not connected over ssh now
	LinkSwitchReasonUnsupportedOS   = "unsupported_os"   // only Linux computers switch from here (amd64, arm64)
	LinkSwitchReasonLinkUnavailable = "link_unavailable" // the hub takes no Persona Link (no TLS port or https address)
	LinkSwitchReasonHubOld          = "hub_old"          // the hub cannot switch computers (an older build)
	LinkSwitchReasonPending         = "pending"          // the user has not confirmed the computer
	LinkSwitchReasonCustomNode      = "custom_node"      // remote_bin or the node's data directory is not the default
	LinkSwitchReasonBusy            = "busy"             // a node update or another switch is running
	LinkSwitchReasonInProgress      = "in_progress"      // a switch of this computer is running (a second start)
	LinkSwitchReasonNoSystemd       = "no_systemd"       // no systemd user services on the computer
	LinkSwitchReasonLingerOff       = "linger_off"       // its services stop when the user signs out (loginctl enable-linger)
	LinkSwitchReasonExistingLink    = "existing_link"    // Persona Link is installed or paired on it already
	LinkSwitchReasonNoNode          = "no_node"          // no node program on the computer to run as a service
	LinkSwitchReasonNoPackage       = "no_package"       // the hub has no Persona Link build for its platform
	LinkSwitchReasonTransferFailed  = "transfer_failed"  // sending Persona Link over ssh failed
	LinkSwitchReasonInstallFailed   = "install_failed"   // installing or pairing on the computer failed
	LinkSwitchReasonLinkTimeout     = "link_timeout"     // it did not connect through Persona Link in time
	LinkSwitchReasonConfigChanged   = "config_changed"   // its entry changed meanwhile
	LinkSwitchReasonInterrupted     = "interrupted"      // the manager restarted during the switch
	LinkSwitchReasonUnknown         = "unknown"

	// LinkSwitchReasonUnsafePermissions: the home folder, ~/.persona or its bin is not the user's own, or may be written by
	// other users (others, or a group other than the user's own private group), who could swap the program the switch runs.
	LinkSwitchReasonUnsafePermissions = "unsafe_permissions"
	// LinkSwitchReasonHubUnanswered: undoing a failed switch needed the hub, which did not answer within the manager's
	// bound (or does not know the call): the computer may still be set to Persona Link.
	LinkSwitchReasonHubUnanswered = "hub_unanswered"
)

// MachineLink is a live persona-link: its build, the hub URL it went to and since when.
type MachineLink struct {
	Version string    `json:"version,omitempty"`
	Address string    `json:"address,omitempty"`
	Since   time.Time `json:"since"`
}

type NodeInfo struct {
	// Protocol, ProtocolMin and Capabilities are the node protocol handshake (internal/nodeproto, AGENTS/protocol/protocol.md
	// "Node handshake"): the node protocol it speaks, the oldest manager protocol it answers, and what it can do.
	// Nodes from before the handshake leave all three out (protocol 0); managers from before it ignore them.
	Protocol           int      `json:"protocol,omitempty"`
	ProtocolMin        int      `json:"protocol_min,omitempty"`
	Capabilities       []string `json:"capabilities,omitempty"`
	NodeUpdate         bool     `json:"node_update,omitempty"`
	NodeUpdateReason   string   `json:"node_update_reason,omitempty"`
	ModelConfiguration bool     `json:"model_configuration,omitempty"`
	Hostname           string   `json:"hostname"`
	OS                 string   `json:"os"`
	Arch               string   `json:"arch"`
	Home               string   `json:"home"`
	DataDir            string   `json:"data_dir,omitempty"`
	HerdrVersion       string   `json:"herdr_version"`
	ClaudeVersion      string   `json:"claude_version"`
	Version            string   `json:"version"`
	System             *System  `json:"system,omitempty"`
	// The terminal adapter reports its decision alongside ClaudeVersion.
	UltracodeStart *UltracodeStart `json:"ultracode_start,omitempty"`
	// Program is the program the node runs as (nodeproto.ProgramPersonad / ProgramPersonaNode) and Executable the file
	// it runs from: an update brings the same kind of program, to that file. Older nodes leave both out (personad, at the
	// machine's remote_bin).
	Program    string `json:"program,omitempty"`
	Executable string `json:"executable,omitempty"`
	// Engines is herdr as the node found it (proto.Machine.Engines). Older nodes leave it out.
	Engines []Engine `json:"engines,omitempty"`
	// MachineUID is the computer's own id (~/.persona/machine-uid, a UUIDv4 made on the node's first run): hubs that
	// both reach it tell it is the same computer. Older nodes leave it out.
	MachineUID string `json:"machine_uid,omitempty"`
	// HerdrRunning and HerdrRunningKnown: whether classic herdr's server answers on this machine now, so the Agents
	// list can offer "Start" instead of waiting for a start to fail. An older node sets neither, and
	// the hub then tells "it does not run" apart from "nobody said".
	HerdrRunning      bool `json:"herdr_running,omitempty"`
	HerdrRunningKnown bool `json:"herdr_running_known,omitempty"`
	// BuiltinPrograms are the extensions' programs built into this node (cua, ego): the hub asks them over
	// plugin.node.call (node/builtin.go). An older node leaves it out, and the hub asks it by the old method names.
	BuiltinPrograms []string `json:"builtin_programs,omitempty"`
	// Clipboard: whether the node reaches a clipboard where it runs (clipboard.get / clipboard.set, capability
	// clipboard). An older node leaves it out.
	Clipboard *ClipboardSupport `json:"clipboard,omitempty"`
	// HomeReal is Home with its links followed, when that is another path (a home reached through a symlink, such as
	// /home/me -> /srv/home/me): the hub cannot resolve another computer's links, and a directory named either way
	// is the same one (remembered kinds of tasks, #8095). Older nodes, and homes that are no link, leave it out.
	HomeReal string `json:"home_real,omitempty"`
	// ClaudePlugin is the Persona plugin for Claude Code there (claudeplugin.go): nil from older nodes and from a
	// node that has not checked yet.
	ClaudePlugin *ClaudePlugin `json:"claude_plugin,omitempty"`
	// Runners is its runner generations and installed build (RunnerBuilds); nil from a node that does not announce
	// nodeproto.RunnerBuilds.
	Runners *RunnerBuilds `json:"runners,omitempty"`
}

// System is what a machine is: OS, hardware, since when it runs (sysmon). Read once when the node
// starts and sent with node.info; the hub keeps the last one of every machine in Postgres.
type System struct {
	OS       string `json:"os"`                  // runtime.GOOS: linux | darwin
	Distro   string `json:"distro"`              // os-release ID (ubuntu, debian, fedora…), "macos"
	Like     string `json:"like,omitempty"`      // os-release ID_LIKE ("ubuntu debian" for Pop!_OS): for the icon
	Name     string `json:"name"`                // "Ubuntu 24.04.1 LTS", "macOS 26.6.2"
	Version  string `json:"version"`             // "24.04", "26.6.2"
	Build    string `json:"build,omitempty"`     // macOS build ("25G83")
	Kernel   string `json:"kernel"`              // "6.8.0-45-generic", "Darwin 25.6.0"
	Arch     string `json:"arch"`                // amd64 | arm64
	Model    string `json:"model,omitempty"`     // "Mac Studio", a PC's DMI product name
	CPU      string `json:"cpu,omitempty"`       // "Apple M1 Ultra", "AMD Ryzen 9 7950X"
	Cores    int    `json:"cores"`               // logical CPUs
	Memory   int64  `json:"memory"`              // bytes
	BootTime int64  `json:"boot_time,omitempty"` // Unix seconds
}

// RunnerBuilds is what a node says of its runner generations (internal/noderunner, AGENTS/operations/node-runners.md):
// node.info's runners, and again in the nodeproto.EventRunnerBuilds event whenever it changes. A node that does not
// announce nodeproto.RunnerBuilds says nothing of them, and nothing is told of its runners from that.
type RunnerBuilds struct {
	// Installed is the generation (RunnerGen) of the build installed on the node; "" when the node cannot tell.
	Installed string `json:"installed,omitempty"`
	// Runners are its live runners, by kind, oldest first.
	Runners []RunnerGeneration `json:"runners"`
}

// RunnerGeneration is one live runner of a node.
type RunnerGeneration struct {
	Kind string `json:"kind"`
	Gen  string `json:"gen"`
	// Current: the runner of its kind that takes new sessions. Installed: it runs the build installed on the node.
	Current   bool `json:"current,omitempty"`
	Installed bool `json:"installed,omitempty"`
	// DrainingSince is when it began to drain (nil for the current one). Pinned: it has drained longer than the node's
	// bound, so it no longer holds back the start of a newer build's runner.
	DrainingSince *time.Time `json:"draining_since,omitempty"`
	Pinned        bool       `json:"pinned,omitempty"`
}

// RunnerGen is a build's generation as a runner names it: its version, lower-cased, with anything else made a hyphen.
func RunnerGen(version string) string {
	b := []byte(strings.ToLower(strings.TrimSpace(version)))
	for i, c := range b {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || i > 0 && (c == '.' || c == '_' || c == '-')) {
			b[i] = '-'
		}
	}
	if len(b) == 0 {
		return "dev"
	}
	if len(b) > 64 {
		b = b[:64]
	}
	return string(b)
}

// RunnerSkew is how a node's runners stand against the build the manager expects there (the hub's, or the build its
// platform resolves to): what the machine list shows and what a task start checks.
type RunnerSkew struct {
	Target    string `json:"target_generation"`
	Installed string `json:"installed_generation,omitempty"`
	// ImageBehind: the build installed on the node is not Target (false while the node cannot tell its build).
	ImageBehind bool `json:"image_behind,omitempty"`
	// Behind are the current runners, one per kind at most, that run another build than Target: a session started
	// now goes to that build.
	Behind []RunnerGeneration `json:"behind,omitempty"`
	// Pinned are the generations that have drained longer than the node's bound.
	Pinned []RunnerGeneration `json:"pinned,omitempty"`
}

// RunnerSkew is info's runners against target. Nil when target is no build ("" or "dev"), or the node does not
// announce nodeproto.RunnerBuilds or has not reported its runners: nothing is claimed then.
func (info NodeInfo) RunnerSkew(target string) *RunnerSkew {
	if target == "" || target == "dev" || info.Runners == nil || !slices.Contains(info.Capabilities, nodeproto.RunnerBuilds) {
		return nil
	}
	s := &RunnerSkew{Target: RunnerGen(target), Installed: info.Runners.Installed}
	s.ImageBehind = s.Installed != "" && s.Installed != s.Target
	for _, r := range info.Runners.Runners {
		if r.Current && r.Gen != s.Target {
			s.Behind = append(s.Behind, r)
		}
		if r.Pinned {
			s.Pinned = append(s.Pinned, r)
		}
	}
	return s
}

// BehindKind is the current runner of kind when it is behind (RunnerSkew.Behind); false for a kind that is not, or
// has no runner, and on a nil skew.
func (s *RunnerSkew) BehindKind(kind string) (RunnerGeneration, bool) {
	if s == nil {
		return RunnerGeneration{}, false
	}
	for _, r := range s.Behind {
		if r.Kind == kind {
			return r, true
		}
	}
	return RunnerGeneration{}, false
}
