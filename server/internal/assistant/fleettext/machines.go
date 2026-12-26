package fleettext

import (
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/extwire"
	"github.com/shannon0321/jarvis/server/internal/launchpolicy"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

// MachineFact makes unknown distinct from a measured zero, with a reason the model can relay.
type MachineFact struct {
	Value  any    `json:"value"`
	Reason string `json:"reason,omitempty"`
}

func Known(v any) MachineFact           { return MachineFact{Value: v} }
func Unknown(reason string) MachineFact { return MachineFact{Reason: reason} }

// MachineFacts is the full per-machine JSON row returned by machines_list.
type MachineFacts struct {
	ID                   string       `json:"id"`
	Name                 string       `json:"name"`
	State                string       `json:"state"`
	StateReason          MachineFact  `json:"state_reason,omitzero"`
	OS                   MachineFact  `json:"os"`
	Cores                MachineFact  `json:"cores"`
	CPUBusyPercent       MachineFact  `json:"cpu_busy_percent"`
	Load                 MachineFact  `json:"load_1m"`
	MemoryAvailableBytes MachineFact  `json:"memory_available_bytes"`
	Swap                 MachineFact  `json:"swap_bytes"`
	DiskFreeBytes        MachineFact  `json:"disk_free_bytes"`
	BatteryPercent       *MachineFact `json:"battery_percent,omitempty"`
	BatteryCharging      *MachineFact `json:"battery_charging,omitempty"`
	TempC                *MachineFact `json:"temp_c,omitempty"`
	SampleAgeSeconds     MachineFact  `json:"sample_age_seconds"`
	WorkingAgents        MachineFact  `json:"working_agents"`
	Launchers            MachineFact  `json:"launchers"`
	FailingLaunchers     MachineFact  `json:"failing_launchers"`
	NodeOutdated         MachineFact  `json:"node_outdated"`
	// ControllerOutdated: the node's serving controller is not the hub's build (node_outdated, kept for older
	// readers). BlockingSessions: its sessions at work that an outdated controller drives itself (headless
	// conversations, companions in it, starts), which it finishes before it activates the new build. DrainingSessions:
	// its sessions at work in runners of an old build (another than the controller's, or the outdated controller's
	// own), which finish there while the activation goes on. Terminal Agents and a current runner's are in neither.
	ControllerOutdated MachineFact `json:"controller_outdated"`
	BlockingSessions   MachineFact `json:"blocking_sessions"`
	DrainingSessions   MachineFact `json:"draining_sessions"`
	// RunnerBuilds: its runners against the hub's build: the kinds whose new sessions start on another build
	// (behind), and the generations that have drained past the node's bound and still run (pinned). Absent while its
	// node does not report its runners: nothing is told of them then.
	RunnerBuilds  *proto.RunnerSkew           `json:"runner_builds,omitempty"`
	Controls      *MachineControls            `json:"controls,omitempty"`
	Android       proto.AndroidState          `json:"android,omitempty"`
	MachinePolicy *launchpolicy.MachinePolicy `json:"machine_policy,omitempty"`
}

// AndroidFact contributes only an observed reason why an enabled phone cannot be used.
func AndroidFact(status proto.AndroidStatus) proto.AndroidState {
	if !status.Enabled || status.Ready {
		return ""
	}
	switch status.State {
	case proto.AndroidLocked, proto.AndroidUnauthorized, proto.AndroidUnplugged, proto.AndroidMissingADB, proto.AndroidMissingRuntime:
		return status.State
	}
	return ""
}

// ApplyMachineSystem fills a machine row's OS and core count from its manager snapshot.
func ApplyMachineSystem(row *MachineFacts, m *proto.Machine) {
	if m == nil {
		return
	}
	if m.System != nil {
		osName := m.System.Name
		if osName == "" {
			osName = m.System.OS
		}
		if osName == "" {
			osName = m.OS
		}
		if osName != "" {
			row.OS = Known(osName)
		}
		if m.System.Cores > 0 {
			row.Cores = Known(m.System.Cores)
		}
	} else if m.OS != "" {
		row.OS = Known(m.OS)
	}
}

// ControlsFacts formats c as machines_list reports it for a Mac that is up or not.
func ControlsFacts(c extwire.MachineControl, id string, up bool, web string, screenDenied bool) *MachineControls {
	out := &MachineControls{ComputerUse: "off", Browser: c.Browser, LiveScreen: Unknown("screen_sharing_off")}
	if c.ComputerUse != "" {
		out.ComputerUse = c.Driver
	}
	switch {
	case !up:
		out.LiveScreen = Unknown("offline")
	case !c.Reported:
		out.LiveScreen = Unknown("status_not_reported")
	case !c.ScreenSharing:
	case web == "":
		out.LiveScreen = Known("available")
	default:
		out.LiveScreen = Known(web + "/screen/" + url.PathEscape(id))
	}
	out.PersonaScreen = c.ScreenPermission
	if screenDenied {
		out.PersonaScreen, out.AllowIn = "missing_after_ask", prompts.RenderPersonaScreenAllow()
	}
	return out
}

// NewMachineFacts returns a MachineFacts row seeded with unknown-reason defaults before probes apply.
func NewMachineFacts(id, name string) MachineFacts {
	return MachineFacts{
		ID: id, Name: name, State: "pending", StateReason: Unknown("connection_pending"),
		OS: Unknown("system_not_reported"), Cores: Unknown("system_not_reported"),
		CPUBusyPercent: Unknown("sample_not_reported"), Load: Unknown("sample_not_reported"),
		MemoryAvailableBytes: Unknown("sample_not_reported"), Swap: Unknown("sample_not_reported"),
		DiskFreeBytes: Unknown("sample_not_reported"), SampleAgeSeconds: Unknown("sample_not_reported"),
		WorkingAgents: Unknown("connection_not_available"), Launchers: Unknown("connection_not_available"),
		FailingLaunchers: Unknown("health_not_available"), NodeOutdated: Unknown("connection_not_available"),
	}
}

// ApplyConnectionState fills a machine row's launchers and reachability state/reason.
func ApplyConnectionState(row *MachineFacts, online, reachable, stale bool, silent time.Duration, m *proto.Machine, launchers []string, hasLaunchers bool) {
	if hasLaunchers {
		row.Launchers = Known(launchers)
	} else if reachable {
		row.Launchers = Unknown("launchers_not_listed")
	}
	switch {
	case stale:
		row.State = "unresponsive"
		row.StateReason = Known(map[string]any{
			"category": "no_recent_report", "last_report_age_seconds": int64(silent.Seconds()),
			"detail": fmt.Sprintf("the link is up but the node has reported nothing for %s", silent.Round(time.Second)),
		})
	case reachable:
		row.State, row.StateReason = "online", MachineFact{}
	case m == nil:
		row.StateReason = Unknown("manager_snapshot_unavailable")
	case m.Error != "":
		row.State, row.StateReason = "offline", Known(map[string]string{"category": ConnectionReason(m.Error), "detail": m.Error})
	case !online:
		row.State, row.StateReason = "offline", Unknown("no_connection_error_reported")
	}
}

// ApplyNodeState fills a machine row's working_agents and node build facts from its node (haveMachine: the manager
// has its snapshot; outdated: nil while the hub's build is not confirmed; runners: its runners against the hub's build,
// RunnerSkewOf) and, when reachable, its sessions (err: they could not be read).
func ApplyNodeState(row *MachineFacts, reachable, haveMachine bool, outdated *bool, list []proto.Session, err error, runners *proto.RunnerSkew) {
	gone := Unknown("connection_not_available")
	row.ControllerOutdated, row.BlockingSessions, row.DrainingSessions = gone, gone, gone
	if !reachable {
		return
	}
	row.RunnerBuilds = runners
	if haveMachine && outdated != nil {
		row.NodeOutdated, row.ControllerOutdated = Known(*outdated), Known(*outdated)
	} else if haveMachine {
		row.NodeOutdated = Unknown("target_version_not_confirmed")
		row.ControllerOutdated = row.NodeOutdated
	}
	if err != nil {
		unread := Unknown("sessions_unavailable")
		row.WorkingAgents, row.BlockingSessions, row.DrainingSessions = unread, unread, unread
		return
	}
	old := outdated != nil && *outdated
	working, blocking, draining := 0, 0, 0
	for _, c := range list {
		if c.IsDeleted() {
			continue
		}
		if !c.HiddenByDirectory() && !c.Assistant && !c.Archived && c.State == proto.StateWorking {
			working++
		}
		switch {
		case !c.AtWork():
		case c.ControllerDriven:
			if old { // a current controller has no activation to hold
				blocking++
			}
		case c.RunnerStale || c.RunnerDriven && old:
			draining++
		}
	}
	row.WorkingAgents, row.BlockingSessions, row.DrainingSessions = Known(working), Known(blocking), Known(draining)
}

// RunnerSkewOf is machine id's runners against the hub's build as devices (the manager's devices) tell them; nil when
// they cannot (devices.RunnerSkew).
func RunnerSkewOf(devices any, id string) *proto.RunnerSkew {
	if d, ok := devices.(interface {
		RunnerSkew(string) *proto.RunnerSkew
	}); ok {
		return d.RunnerSkew(id)
	}
	return nil
}

// MachineControls is what can be done on a Mac besides handing work to its Agents.
type MachineControls struct {
	ComputerUse   string      `json:"computer_use"`
	Browser       bool        `json:"browser"`
	LiveScreen    MachineFact `json:"live_screen"`
	PersonaScreen string      `json:"persona_screen,omitempty"`
	AllowIn       string      `json:"allow_in,omitempty"`
}

// MachineSummary holds the compact per-machine runtime facts shown in agents_list(include_status=true).
type MachineSummary struct {
	ID, Name, State, Reason string
	Cores                   int
	HasCores                bool
	Load                    float64
	HasLoad                 bool
	MemAvailBytes           int64
	HasMemAvail             bool
	WorkingAgents           int
	HasWorkingAgents        bool
	Launchers               []string
	FailingLaunchers        []string
	PolicySummary           string
	// RunnersBehind and PinnedRunners: "<kind>:<generation>" of RunnerBuilds' behind and pinned runners.
	RunnersBehind, PinnedRunners []string
}

// ApplyMetricSample populates resource fields on row from a node's latest MetricSample.
func ApplyMetricSample(row *MachineFacts, sample *proto.MetricSample, reachable bool, connected time.Time, now time.Time) {
	if sample == nil {
		return
	}
	age := now.Sub(time.Unix(sample.T, 0)).Seconds()
	if age < 0 {
		row.SampleAgeSeconds = Unknown("sample_clock_in_future")
		row.CPUBusyPercent, row.Load, row.MemoryAvailableBytes, row.Swap, row.DiskFreeBytes = Unknown("sample_clock_in_future"), Unknown("sample_clock_in_future"), Unknown("sample_clock_in_future"), Unknown("sample_clock_in_future"), Unknown("sample_clock_in_future")
		return
	}
	row.SampleAgeSeconds = Known(age)
	reason := "sample_stale"
	if age <= 30 && reachable {
		reason = "metric_not_reported"
		if !connected.IsZero() && sample.T <= connected.Unix() {
			reason = "sample_before_current_connection"
		}
	} else if age <= 30 {
		reason = "connection_not_available"
	}
	row.CPUBusyPercent, row.Load, row.MemoryAvailableBytes, row.Swap, row.DiskFreeBytes = Unknown(reason), Unknown(reason), Unknown(reason), Unknown(reason), Unknown(reason)
	if reason != "metric_not_reported" {
		return
	}
	if sample.CPU != nil {
		row.CPUBusyPercent = Known(*sample.CPU)
	}
	if sample.Load != nil {
		row.Load = Known(*sample.Load)
	}
	if sample.MemTotal > 0 && sample.MemUsed > 0 && sample.MemUsed <= sample.MemTotal {
		row.MemoryAvailableBytes = Known(sample.MemTotal - sample.MemUsed)
	} else {
		row.MemoryAvailableBytes = Unknown("memory_measurement_missing_or_ambiguous")
	}
	if sample.SwapTotal > 0 && sample.SwapUsed >= 0 && sample.SwapUsed <= sample.SwapTotal {
		row.Swap = Known(map[string]int64{"used": sample.SwapUsed, "total": sample.SwapTotal})
	} else {
		row.Swap = Unknown("swap_measurement_missing_or_ambiguous")
	}
	if sample.DiskTotal > 0 && sample.DiskUsed > 0 && sample.DiskUsed <= sample.DiskTotal {
		row.DiskFreeBytes = Known(sample.DiskTotal - sample.DiskUsed)
	} else {
		row.DiskFreeBytes = Unknown("disk_measurement_missing_or_ambiguous")
	}
	if sample.BatteryPercent != nil {
		f := Known(*sample.BatteryPercent)
		row.BatteryPercent = &f
		if sample.BatteryCharging != nil {
			c := Known(*sample.BatteryCharging)
			row.BatteryCharging = &c
		}
	}
	if sample.TempC != nil {
		f := Known(*sample.TempC)
		row.TempC = &f
	}
}

// ConnectionReason classifies a node connection error into the same categories as the machine page.
func ConnectionReason(err string) string {
	t := strings.ToLower(err)
	for _, group := range []struct {
		name  string
		terms []string
	}{
		{"authentication", []string{"permission denied", "publickey", "authentication", "unauthorized", "unauthorised", "invalid token", "invalid_token", "forbidden", "host key verification", "access denied", "401", "403"}},
		{"version", []string{"version mismatch", "protocol version", "unknown method", "incompatible"}},
		{"timeout", []string{"timed out", "timeout", "deadline exceeded", "no pong"}},
		{"unreachable", []string{"refused", "no route", "unreachable", "could not resolve", "no such host", "network is", "connection reset", "connection closed", "connection lost", "broken pipe", "eof", "node exited", "waiting for", "lookup ", "dial "}},
	} {
		for _, term := range group.terms {
			if strings.Contains(t, term) {
				return group.name
			}
		}
	}
	return "unknown"
}

// FormatMachineFactsSummary projects full MachineFacts rows into compact one-line summaries,
// stripping static model_profile tables and verbose JSON wrappers.
func FormatMachineFactsSummary(rows []MachineFacts, complete bool, excluded int, failingNames func(any) []string) string {
	out := make([]MachineSummary, 0, len(rows))
	for _, r := range rows {
		ms := MachineSummary{ID: r.ID, Name: r.Name, State: r.State}
		if reason, ok := r.StateReason.Value.(map[string]string); ok {
			ms.Reason = reason["category"]
		} else if reason, ok := r.StateReason.Value.(map[string]any); ok {
			ms.Reason, _ = reason["category"].(string)
		}
		if v, ok := r.Cores.Value.(int); ok {
			ms.Cores, ms.HasCores = v, true
		}
		if v, ok := r.Load.Value.(float64); ok {
			ms.Load, ms.HasLoad = v, true
		}
		if v, ok := r.MemoryAvailableBytes.Value.(int64); ok {
			ms.MemAvailBytes, ms.HasMemAvail = v, true
		}
		if v, ok := r.WorkingAgents.Value.(int); ok {
			ms.WorkingAgents, ms.HasWorkingAgents = v, true
		}
		if v, ok := r.Launchers.Value.([]string); ok {
			ms.Launchers = v
		}
		if failingNames != nil {
			ms.FailingLaunchers = failingNames(r.FailingLaunchers.Value)
		}
		ms.PolicySummary = r.MachinePolicy.CompactSummary()
		if r.RunnerBuilds != nil {
			ms.RunnersBehind, ms.PinnedRunners = runnerNames(r.RunnerBuilds.Behind), runnerNames(r.RunnerBuilds.Pinned)
		}
		out = append(out, ms)
	}
	return FormatMachineSummaries(out, complete, excluded)
}

// FormatMachineSummaries formats machines as one compact line per computer without static model_profile tables.
func FormatMachineSummaries(rows []MachineSummary, complete bool, excluded int) string {
	var b strings.Builder
	if len(rows) == 0 {
		b.WriteString("No computers listed.")
	}
	for i, r := range rows {
		if i > 0 {
			b.WriteByte('\n')
		}
		b.WriteString("- ")
		b.WriteString(r.ID)
		if r.Name != "" && r.Name != r.ID {
			fmt.Fprintf(&b, " (%s)", r.Name)
		}
		if r.Reason != "" {
			fmt.Fprintf(&b, " [%s: %s]", r.State, r.Reason)
		} else {
			fmt.Fprintf(&b, " [%s]", r.State)
		}
		if r.HasCores {
			fmt.Fprintf(&b, " · cores=%d", r.Cores)
		}
		if r.HasLoad {
			fmt.Fprintf(&b, " · load=%.2f", r.Load)
		}
		if r.HasMemAvail {
			fmt.Fprintf(&b, " · mem=%s", formatBytes(r.MemAvailBytes))
		}
		if r.HasWorkingAgents {
			fmt.Fprintf(&b, " · working=%d", r.WorkingAgents)
		}
		if len(r.Launchers) > 0 {
			fmt.Fprintf(&b, " · launchers=%s", strings.Join(r.Launchers, ","))
		}
		if len(r.FailingLaunchers) > 0 {
			fmt.Fprintf(&b, " · failing=%s", strings.Join(r.FailingLaunchers, ","))
		}
		if r.PolicySummary != "" {
			fmt.Fprintf(&b, " · policy=%s", r.PolicySummary)
		}
		if len(r.RunnersBehind) > 0 {
			fmt.Fprintf(&b, " · runners_behind_hub=%s", strings.Join(r.RunnersBehind, ","))
		}
		if len(r.PinnedRunners) > 0 {
			fmt.Fprintf(&b, " · pinned_runners=%s", strings.Join(r.PinnedRunners, ","))
		}
	}
	var notes []string
	if !complete {
		notes = append(notes, "incomplete list")
	}
	if excluded > 0 {
		notes = append(notes, fmt.Sprintf("%d excluded", excluded))
	}
	if len(notes) > 0 {
		if b.Len() > 0 {
			b.WriteByte('\n')
		}
		fmt.Fprintf(&b, "(%s)", strings.Join(notes, "; "))
	}
	return b.String()
}

func runnerNames(runners []proto.RunnerGeneration) []string {
	out := make([]string, 0, len(runners))
	for _, r := range runners {
		out = append(out, r.Kind+":"+r.Gen)
	}
	return out
}

func formatBytes(n int64) string {
	const (
		kib = 1024
		mib = 1024 * kib
		gib = 1024 * mib
	)
	switch {
	case n >= gib:
		return fmt.Sprintf("%.1fGiB", float64(n)/float64(gib))
	case n >= mib:
		return fmt.Sprintf("%.0fMiB", float64(n)/float64(mib))
	case n >= kib:
		return fmt.Sprintf("%.0fKiB", float64(n)/float64(kib))
	default:
		return fmt.Sprintf("%dB", n)
	}
}
