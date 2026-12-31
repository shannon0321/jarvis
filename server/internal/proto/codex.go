package proto

import (
	"maps"
	"path/filepath"
	"slices"
	"strings"
)

// CodexConfig is the non-secret inventory remembered by the hub. Live owners and connection generations are never persisted.
type CodexConfig struct {
	BlockedIDs []string `json:"blocked_ids,omitempty"`
	// BlockedHomes are the patterns of the Codex homes kept out on the computer (CodexHomePatterns), as its node holds to
	// them: the node reports them with the rest, and the hub keeps none of their homes (WithoutBlockedHomes).
	BlockedHomes []string `json:"blocked_homes,omitempty"`
	Discovery    *bool    `json:"discovery,omitempty"`
	Homes        []string `json:"homes,omitempty"`
	// UsageHomes, when present, contains explicitly configured homes, separate from retained session inventory.
	UsageHomes *[]string         `json:"usage_homes,omitempty"`
	LegacyHome string            `json:"legacy_home,omitempty"`
	Servers    []CodexServer     `json:"servers,omitempty"`
	Joined     map[string]string `json:"joined,omitempty"` // public session id -> stable instance id
}

const (
	CodexInventoryEvent  = "codex.inventory"
	CodexInventoryConfig = "codex"
)

// MergeInventory keeps local thread identity and applies the incoming discovery setting,
// homes and servers. A stable server ID has one slot, even in a legacy record
// containing several entries for it. The last definition wins.
func (base CodexConfig) MergeInventory(incoming CodexConfig) CodexConfig {
	if incoming.Discovery != nil {
		base.Discovery = Bool(*incoming.Discovery)
	}
	var homes []string
	for _, list := range [][]string{base.Homes, incoming.Homes} {
		for _, home := range list {
			if !slices.Contains(homes, home) {
				homes = append(homes, home)
			}
		}
	}
	base.Homes = homes
	base.Servers = MergeCodexServers(base.Servers, incoming.Servers)
	return base
}

// MergeCodexServers selects the last definition for each ID before path validation.
// Dropping a blocked winner first would revive its superseded endpoint.
func MergeCodexServers(lists ...[]CodexServer) []CodexServer {
	var out []CodexServer
	for _, list := range lists {
		for _, s := range list {
			if i := slices.IndexFunc(out, func(v CodexServer) bool { return v.ID == s.ID }); i >= 0 {
				out[i] = s
			} else {
				out = append(out, s)
			}
		}
	}
	return out
}

// ConfigureInventory applies the machine's explicit inputs before filtering. A blocked
// replacement must not uncover an older endpoint with the same ID.
func (kept CodexConfig) ConfigureInventory(inputs CodexConfig, home, real string) CodexConfig {
	return kept.MergeInventory(inputs).WithUsageHomes(inputs.Homes, MergeCodexServers(inputs.Servers)).WithoutBlockedHomesOn(home, real)
}

// InventoryReport normalizes a snapshot from a peer that may still send duplicate IDs.
func (cfg CodexConfig) InventoryReport(home, real string) CodexConfig {
	cfg.Servers = MergeCodexServers(cfg.Servers)
	return cfg.WithoutBlockedHomesOn(home, real)
}

// WithUsageHomes attaches the active configuration separately from historical inventory.
func (c CodexConfig) WithUsageHomes(homes []string, servers []CodexServer) CodexConfig {
	active := append([]string{}, homes...)
	for _, server := range servers {
		if server.ID != "" && server.Home != "" && server.Endpoint != "" {
			active = append(active, server.Home)
		}
	}
	c.UsageHomes = &active
	return c
}

type CodexServer struct {
	ID       string `json:"id"`
	Home     string `json:"home"`
	Endpoint string `json:"endpoint"`
	Name     string `json:"name,omitempty"`
}

type SessionCapabilities struct {
	// TurnReceipts is a built-in driver's replay channel. The Manager consumes it before presenting the row.
	TurnReceipts *TurnReceipts `json:"turn_receipts,omitempty"`
	Read         bool          `json:"read"`
	Send         bool          `json:"send"`
	Interrupt    bool          `json:"interrupt"`
	Approve      bool          `json:"approve"`
	Terminal     bool          `json:"terminal"`
	Attach       bool          `json:"attach"`
	// PluginInput: a Claude outside Persona's terminals whose Persona plugin polls the node: the owner's own messages
	// go in as their input while it rests, not as another session's through its inbox (docs/integrations/
	// claude-integration.md "Owner input through the Persona plugin"). Absent from older nodes and everywhere else.
	PluginInput bool `json:"plugin_input,omitempty"`
	// PermissionModes are the permission modes session.modes takes for a session whose agent is not Claude Code (Modes
	// is about Claude Code's five), as a runtime's row lists them (#8261): default, the agent's own approval, and
	// bypassPermissions where it has an Allow all (Paseo's Auto Accept and Codex's full-access). The apps offer a
	// switch between them with two or more; its PermissionMode bypassPermissions is Allow all, any other (none too)
	// its own. Here rather than on Session, which has no room left (TestSessionFitsItsSizeClass), in the bools' padding.
	// Absent from older nodes and hubs, and wherever Modes is true.
	PermissionModes PermissionModeSet `json:"permission_modes,omitempty"`
	// ResumeBy: who may bring this stopped Agent back, decided by its node (ResumeActors). Absent from older nodes and
	// while it runs.
	ResumeBy Actors `json:"resume_by,omitempty"`
	// StopCause qualifies stopped-session recovery; absent/unknown never permits a supervisor resume.
	StopCause StopCause `json:"stop_cause,omitempty"`
	// DelegatedResume: this stopped Agent's node takes session.start's resume_delegated for it, the main conversation's
	// resume for the owner of an Agent that ended without an owner's Stop (StopCause.AllowsDelegatedResume). Absent
	// from older nodes, which refuse such a resume: only the owner's Resume brings those Agents back there.
	DelegatedResume bool `json:"delegated_resume,omitempty"`
	// RuntimeReadyAt is the Node-observed runtime connection time in Unix seconds.
	RuntimeReadyAt uint32 `json:"runtime_ready_at,omitempty"`
	// Sandbox is the observed execution policy, independent of the approval mode.
	Sandbox string `json:"sandbox,omitempty"`
	Fork    bool   `json:"fork,omitempty"`
	// QueueNextTurn permits selecting next-turn queueing in session.send.
	QueueNextTurn bool `json:"queue_next_turn,omitempty"`
	// NativeSlashCommands marks a Codex pane whose native commands bypass the app-server prompt route.
	NativeSlashCommands bool `json:"native_slash_commands,omitempty"`
	// NativeSteer is the node's observation used to project the standard harness capability.
	NativeSteer bool `json:"-"`
	// Close is independent of terminal access. Absent on older nodes, where clients retain terminal-only closing.
	Close *bool `json:"close,omitempty"`
	// Rename permits session.rename's title without a terminal (a runtime's session, #6294). Absent on older nodes,
	// where clients keep renaming for terminal sessions only.
	Rename *bool `json:"rename,omitempty"`
	// Modes: the apps' permission mode and effort chips can change this session (session.modes). Absent (nil) from a node
	// older than it, where the apps keep guessing from agent and source_kind; false where a change would only be refused
	// (a Claude outside Persona's terminals, a runtime that did not declare caps.modes). A pointer so a hub that decodes
	// an older node's row and encodes it again keeps it absent.
	Modes *bool `json:"modes,omitempty"`
	// Ultracode permits changing the workflow independently of the observed Session.Ultracode.
	// An older node or hub leaves the capability absent.
	Ultracode *bool `json:"ultracode,omitempty"`
	// Model explicitly permits changing the model through session.modes. Absent preserves older clients' heuristics.
	Model        *bool `json:"model,omitempty"`
	QueueEdit    *bool `json:"queue_edit,omitempty"`
	QueueSendNow *bool `json:"queue_send_now,omitempty"`
	// Rewind permits returning to before a user message. RewindCode additionally permits restoring files.
	// Absent preserves older clients' Claude terminal behavior.
	Rewind     *bool `json:"rewind,omitempty"`
	RewindCode *bool `json:"rewind_code,omitempty"`
	// Takeover is advertised for eligible local Codex CLI and released Desktop threads.
	Takeover *CodexTakeover `json:"takeover,omitempty"`
	// Harness is the optional normalized descriptor advertised by newer nodes.
	Harness *HarnessCapabilities `json:"harness,omitempty"`
}

type CodexTakeover struct {
	Running         bool   `json:"running"`
	CanResume       bool   `json:"can_resume"`
	Reason          string `json:"reason,omitempty"`
	ReleasedDesktop bool   `json:"released_desktop,omitempty"`
}

// CanModes is a Modes value.
func CanModes(on bool) *bool { return &on }

// Bool returns a pointer to on for optional capability flags.
func Bool(on bool) *bool { return &on }

// Blocked Codex homes: per computer, patterns of Codex homes (CODEX_HOME) the user keeps out of Persona, such as the
// home an automation or another program runs Codex with (persona_settings agents.blocked_codex_homes). The node
// neither looks in a matching home (its rollouts and databases) nor connects to its app-servers, and lists none of its
// threads; the hub keeps none of it in the computer's Codex inventory. The patterns have the syntax and the matcher of
// the blocked Claude config directories (DirPatternMatchedBy). The computer's own default home (LegacyHome) is never
// blocked, as the node's default Claude config directory is not.

// CodexHomePatterns are patterns as CodexConfig.BlockedHomes holds them: cleaned (CleanClaudeDirPatterns), "~/" the
// computer's home, and the folders before the first glob spelled as the node names Codex homes, through their links
// (resolve: the path with its links followed, as far as it exists). A folder name glob ("*x*") stays as written.
// Held so, they match a home without knowing the computer's.
func CodexHomePatterns(patterns []string, home string, resolve func(string) string) []string {
	out := []string{}
	for _, p := range CleanClaudeDirPatterns(patterns) {
		if p = ExpandHome(p, home); filepath.IsAbs(p) {
			parts := strings.Split(p, string(filepath.Separator))
			glob := slices.IndexFunc(parts, func(s string) bool { return strings.ContainsAny(s, "*?[") })
			if glob < 0 {
				glob = len(parts)
			}
			if literal := strings.Join(parts[:glob], string(filepath.Separator)); literal != "" {
				p = filepath.Join(append([]string{resolve(literal)}, parts[glob:]...)...)
			}
		}
		out = append(out, p)
	}
	return out
}

// HomeBlocked: home (absolute, as the node names it) is one of c.BlockedHomes or under one.
func (c CodexConfig) HomeBlocked(home string) bool {
	return c.homeBlockedOn(home, "", "")
}

func (c CodexConfig) homeBlockedOn(dir, home, real string) bool {
	if dir == "" || len(c.BlockedHomes) == 0 {
		return false
	}
	named := func(p string) string { return HomeNamed(ExpandHome(p, home), home, real) }
	d := named(dir)
	if d == named(c.LegacyHome) {
		return false
	}
	// A glob can start above the home. Match both directory spellings
	// against the original patterns instead of rewriting a glob's prefix.
	physical := HomeNamed(d, real, home)
	return DirPatternMatchedBy(d, home, c.BlockedHomes) != "" ||
		physical != d && DirPatternMatchedBy(physical, real, c.BlockedHomes) != ""
}

// WithoutBlockedHomes is c without the homes its BlockedHomes block and without the app-servers in them.
func (c CodexConfig) WithoutBlockedHomes() CodexConfig {
	return c.WithoutBlockedHomesOn("", "")
}

// WithoutBlockedHomesOn also matches configured paths written with ~ or
// either spelling of the remote computer's home.
func (c CodexConfig) WithoutBlockedHomesOn(home, real string) CodexConfig {
	if len(c.BlockedHomes) == 0 {
		return c
	}
	blocked := func(dir string) bool { return c.homeBlockedOn(dir, home, real) }
	c.Homes = slices.DeleteFunc(slices.Clone(c.Homes), blocked)
	if c.UsageHomes != nil {
		active := slices.DeleteFunc(append([]string{}, *c.UsageHomes...), blocked)
		c.UsageHomes = &active
	}
	c.Servers = slices.DeleteFunc(slices.Clone(c.Servers), func(s CodexServer) bool { return blocked(s.Home) })
	return c
}

// Clone is c with slices and a map of its own; Joined is never nil.
func (c CodexConfig) Clone() CodexConfig {
	c.BlockedIDs = slices.Clone(c.BlockedIDs)
	c.BlockedHomes = slices.Clone(c.BlockedHomes)
	c.Homes = slices.Clone(c.Homes)
	if c.UsageHomes != nil {
		active := append([]string{}, *c.UsageHomes...)
		c.UsageHomes = &active
	}
	c.Servers = slices.Clone(c.Servers)
	joined := make(map[string]string, len(c.Joined))
	maps.Copy(joined, c.Joined)
	c.Joined = joined
	return c
}
