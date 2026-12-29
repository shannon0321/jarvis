package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistant/mcpsources"
	"github.com/shannon0321/jarvis/server/internal/db/managerstore"
	"github.com/shannon0321/jarvis/server/internal/extwire"
	"github.com/shannon0321/jarvis/server/internal/node/androidmcp"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
)

type resourceDevs struct {
	*fleetDevs
	machines map[string]*proto.Machine
	samples  map[string]*proto.MetricSample
	versions map[string]*bool
}

func (d *resourceDevs) MachineResources(id string) (*proto.Machine, *proto.MetricSample, *bool) {
	return d.machines[id], d.samples[id], d.versions[id]
}

// controlsExt is extensions that say what can be done on each Mac (machineControlSource), and nothing else.
type controlsExt struct {
	controls map[string]extwire.MachineControl
}

func (e *controlsExt) MachineControls() map[string]extwire.MachineControl { return e.controls }

func TestMachinesListShowsCurrentModelProfileAndTimezone(t *testing.T) {
	s, _, store := modelService(t)
	s.devs = &resourceDevs{fleetDevs: newFleetDevs()}
	setSettings(t, s, func(v *Settings) { v.Timezone = "Asia/Shanghai" })
	fast := ModelTier{
		Launcher: "codex", Model: "example-model", Effort: "high", Speed: "fast", PermissionMode: "plan",
		Description: "Use for fast reviews",
	}
	profiles := modelProfiles{Profiles: []ModelProfile{{
		ID: "review", Name: "Review", Tiers: map[string]ModelTier{"fast": fast, "default": {Launcher: "claude"}},
	}}}
	if err := store.PutSetting(t.Context(), modelProfilesKey, profiles); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ id, status, name string }{
		{"review", "active", "Review"}, {"removed", "missing", ""}, {"", "none", ""},
	} {
		if err := store.PutSetting(t.Context(), modelProfileStateKey, modelProfileState{Active: tc.id}); err != nil {
			t.Fatal(err)
		}
		brief, err := runJSON(t, s, "owner-chat", "machines_list", map[string]any{})
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(brief, `"tiers"`) || tc.status == "active" && !strings.Contains(brief, `"tier_names":["default","fast"]`) {
			t.Fatalf("a default machines_list listed the tier table or lost the tier names: %s", brief)
		}
		out, err := runJSON(t, s, "owner-chat", "machines_list", map[string]any{"include_models": true})
		if err != nil {
			t.Fatal(err)
		}
		if len(out) <= len(brief) && tc.status == "active" {
			t.Fatalf("include_models=true returned no more than the default (%d <= %d bytes)", len(out), len(brief))
		}
		var got struct {
			ModelProfile machineModelProfile `json:"model_profile"`
			Timezone     string              `json:"timezone"`
		}
		if err := json.Unmarshal([]byte(out), &got); err != nil {
			t.Fatal(err)
		}
		p := got.ModelProfile
		if got.Timezone != "Asia/Shanghai" || p.Status != tc.status || p.ID != tc.id || p.Name != tc.name {
			t.Fatalf("machines_list: %+v", got)
		}
		if tc.status == "active" {
			want := []machineModelTier{{Name: "default", ModelTier: ModelTier{Launcher: "claude"}}, {Name: "fast", ModelTier: fast}}
			if !slices.Equal(p.Tiers, want) {
				t.Fatalf("tiers = %+v, want %+v", p.Tiers, want)
			}
		} else if p.Tiers == nil || len(p.Tiers) != 0 {
			t.Fatalf("tiers for %s = %+v, want an empty array", tc.status, p.Tiers)
		}
	}
}

func TestMachinesListFacts(t *testing.T) {
	f := newFakeHub()
	f.devices = []Device{
		{ID: "active", Name: "Active", Online: true, Reachable: true},
		{ID: "stale", Name: "Stale", Online: true, Reachable: true},
		{ID: "offline", Name: "Offline"},
		{ID: "pending", Name: "Pending", Online: true},
	}
	f.devicesFull = true
	f.devicesOther = []string{"excluded"}
	f.sessions["active"] = []proto.Session{{SessionID: "one", Status: proto.StatusWorking}, {SessionID: "archived", Status: proto.StatusWorking, Archived: true}, {SessionID: "idle", Status: proto.StatusIdle}}
	f.sessions["stale"] = nil
	cpu, load, outdated := 0.0, 1.5, false
	d := &resourceDevs{fleetDevs: newFleetDevs(), machines: map[string]*proto.Machine{
		"active": {System: &proto.System{Name: "Example OS", Cores: 8}},
		"stale":  {}, "offline": {Error: "connection timed out"}, "pending": {},
	}, samples: map[string]*proto.MetricSample{
		"active": {T: time.Now().Unix(), CPU: &cpu, Load: &load, MemTotal: 100, MemUsed: 40, SwapTotal: 50, SwapUsed: 10, DiskTotal: 200, DiskUsed: 150},
		"stale":  {T: time.Now().Add(-31 * time.Second).Unix(), CPU: &cpu, MemTotal: 100, MemUsed: 40},
	}, versions: map[string]*bool{"active": &outdated}}
	d.add("active", "Active")
	d.setSessions("active", f.sessions["active"])
	d.add("stale", "Stale")
	s := newTestService(t, f)
	s.devs = d
	seedHealthRecords(t, s, LauncherHealth{Machine: "active", Launcher: "broken", State: healthFailing, CheckedAt: time.Now()}, LauncherHealth{Machine: "active", Launcher: "old", State: healthFailing, CheckedAt: time.Now().Add(-24 * time.Hour)})
	text, err := s.runTool(context.Background(), "", "", "machines_list", json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(text, `"reason":"not_applicable"`) || strings.Count(text, `"state_reason":`) != 2 {
		t.Fatalf("machines_list should omit only the inapplicable state reasons: %s", text)
	}
	var out struct {
		Machines []machineFacts `json:"machines"`
		Complete bool           `json:"complete"`
		Excluded int            `json:"excluded_count"`
	}
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatal(err)
	}
	if !out.Complete || out.Excluded != 1 || len(out.Machines) != 4 {
		t.Fatalf("list: %s", text)
	}
	a, b, c, p := out.Machines[0], out.Machines[1], out.Machines[2], out.Machines[3]
	if a.State != "online" || a.OS.Value != "Example OS" || a.Cores.Value != float64(8) || a.CPUBusyPercent.Value != float64(0) || a.MemoryAvailableBytes.Value != float64(60) || a.DiskFreeBytes.Value != float64(50) || a.WorkingAgents.Value != float64(1) || a.NodeOutdated.Value != false {
		t.Fatalf("active: %s", text)
	}
	if swap, ok := a.Swap.Value.(map[string]any); a.TempC != nil || !ok || swap["used"] != float64(10) {
		t.Fatalf("measured swap or unreported temperature was altered: %s", text)
	}
	failed, ok := a.FailingLaunchers.Value.([]any)
	if !ok || len(failed) != 1 {
		t.Fatalf("launcher failures: %s", text)
	}
	if b.CPUBusyPercent.Value != nil || b.CPUBusyPercent.Reason != "sample_stale" || b.SampleAgeSeconds.Value == nil {
		t.Fatalf("stale: %s", text)
	}
	if c.State != "offline" || c.WorkingAgents.Value != nil || c.NodeOutdated.Value != nil {
		t.Fatalf("offline: %s", text)
	}
	reason, ok := c.StateReason.Value.(map[string]any)
	if !ok || reason["category"] != "timeout" {
		t.Fatalf("offline reason: %s", text)
	}
	if p.State != "pending" || p.StateReason.Reason != "connection_pending" {
		t.Fatalf("pending: %s", text)
	}
}

func TestMachinesListReconnectAndOSFallback(t *testing.T) {
	f := newFakeHub()
	f.devices = []Device{{ID: "box", Online: true, Reachable: true}}
	d := &resourceDevs{fleetDevs: newFleetDevs(), machines: map[string]*proto.Machine{"box": {OS: "linux", System: &proto.System{}}}, samples: map[string]*proto.MetricSample{"box": {T: time.Now().Add(-10 * time.Second).Unix(), MemTotal: 100, MemUsed: 40}}}
	node := d.add("box", "Box")
	node.connected = time.Now().Add(-2 * time.Second)
	s := newTestService(t, f)
	s.devs = d
	text, err := s.toolMachinesList(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Machines []machineFacts `json:"machines"`
	}
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatal(err)
	}
	m := out.Machines[0]
	if m.OS.Value != "linux" || m.MemoryAvailableBytes.Value != nil || m.MemoryAvailableBytes.Reason != "sample_before_current_connection" || m.SampleAgeSeconds.Value == nil {
		t.Fatalf("reconnected machine: %s", text)
	}
}

func TestMachinesListAmbiguousAndMissing(t *testing.T) {
	f := newFakeHub()
	f.devices = []Device{{ID: "box", Online: true, Reachable: true}}
	f.sessions["box"] = nil
	f.sessionsFail["box"] = 1
	d := &resourceDevs{fleetDevs: newFleetDevs(), machines: map[string]*proto.Machine{"box": {}}, samples: map[string]*proto.MetricSample{"box": {T: time.Now().Unix(), MemTotal: 100, DiskTotal: 100}}}
	s := newTestService(t, f)
	s.devs = d
	text, err := s.toolMachinesList(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Machines []machineFacts `json:"machines"`
	}
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatal(err)
	}
	m := out.Machines[0]
	if m.CPUBusyPercent.Reason != "metric_not_reported" || m.MemoryAvailableBytes.Reason != "memory_measurement_missing_or_ambiguous" || m.Swap.Reason != "swap_measurement_missing_or_ambiguous" || m.DiskFreeBytes.Reason != "disk_measurement_missing_or_ambiguous" || m.WorkingAgents.Reason != "sessions_unavailable" || m.NodeOutdated.Reason != "target_version_not_confirmed" {
		t.Fatalf("unexpected facts: %s", text)
	}
	if m.BatteryPercent != nil || m.BatteryCharging != nil || m.TempC != nil {
		t.Fatalf("expected nil battery/temp when absent: %s", text)
	}
}

func TestMachinesListBatteryAndTemp(t *testing.T) {
	f := newFakeHub()
	f.devices = []Device{{ID: "laptop", Online: true, Reachable: true}, {ID: "desktop", Online: true, Reachable: true}}
	batt, chg, temp := 88.0, true, 54.2
	d := &resourceDevs{
		fleetDevs: newFleetDevs(),
		machines:  map[string]*proto.Machine{"laptop": {}, "desktop": {}},
		samples: map[string]*proto.MetricSample{
			"laptop":  {T: time.Now().Unix(), MemTotal: 100, DiskTotal: 100, BatteryPercent: &batt, BatteryCharging: &chg, TempC: &temp},
			"desktop": {T: time.Now().Unix(), MemTotal: 100, DiskTotal: 100},
		},
	}
	s := newTestService(t, f)
	s.devs = d
	text, err := s.toolMachinesList(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Machines []map[string]any `json:"machines"`
	}
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Machines) != 2 {
		t.Fatalf("machines = %d", len(out.Machines))
	}
	laptop, desktop := out.Machines[0], out.Machines[1]
	if laptop["battery_percent"] == nil || laptop["battery_charging"] == nil || laptop["temp_c"] == nil {
		t.Fatalf("laptop missing battery/temp: %v", laptop)
	}
	if _, ok := desktop["battery_percent"]; ok {
		t.Fatalf("desktop must omit battery_percent: %v", desktop)
	}
	if _, ok := desktop["battery_charging"]; ok {
		t.Fatalf("desktop must omit battery_charging: %v", desktop)
	}
	if _, ok := desktop["temp_c"]; ok {
		t.Fatalf("desktop must omit temp_c: %v", desktop)
	}
}

func TestMachinesListSilentNodeIsNotOnline(t *testing.T) {
	f := newFakeHub()
	f.devices = []Device{
		{ID: "mini", Name: "Mini", Online: true, Reachable: true},
		{ID: "fresh", Name: "Fresh", Online: true, Reachable: true},
		{ID: "reconnected", Name: "Reconnected", Online: true, Reachable: true},
	}
	f.devicesFull = true
	d := &resourceDevs{fleetDevs: newFleetDevs(), machines: map[string]*proto.Machine{"mini": {}, "fresh": {}, "reconnected": {}},
		samples: map[string]*proto.MetricSample{
			"mini":        {T: time.Now().Add(-27 * time.Minute).Unix()},
			"fresh":       {T: time.Now().Add(-20 * time.Second).Unix()},
			"reconnected": {T: time.Now().Add(-27 * time.Minute).Unix()},
		}, versions: map[string]*bool{}}
	for _, id := range []string{"mini", "fresh", "reconnected"} {
		d.add(id, id)
	}
	d.mu.Lock()
	d.fleetDevs.machines["reconnected"].connected = time.Now().Add(-10 * time.Second)
	d.mu.Unlock()
	s := newTestService(t, f)
	s.devs = d
	text, err := s.runTool(context.Background(), "", "", "machines_list", json.RawMessage(`{}`))
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Machines []machineFacts `json:"machines"`
	}
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatal(err)
	}
	mini, fresh, rec := out.Machines[0], out.Machines[1], out.Machines[2]
	reason, ok := mini.StateReason.Value.(map[string]any)
	if mini.State != "unresponsive" || !ok || reason["category"] != "no_recent_report" || reason["last_report_age_seconds"].(float64) < 1500 {
		t.Fatalf("silent node reported as %q: %s", mini.State, text)
	}
	if fresh.State != "online" || rec.State != "online" {
		t.Fatalf("fresh/reconnected must stay online: %s", text)
	}
	agents := s.describeAgents(context.Background(), "all", "", "")
	if !strings.Contains(agents, "unresponsive machines") || !strings.Contains(agents, "Mini") || strings.Contains(agents, "Fresh (") {
		t.Fatalf("agents_list: %s", agents)
	}
}

// machines_list says what each computer can start (its launchers) and, on a Mac computer use or the browser is on
// for, what can be done there now: the driver, the browser, the live screen's page or why it does not open, and
// Persona Screen's permission with where the user allows it once macOS has asked.
func TestMachinesListSaysWhatEachComputerCanDo(t *testing.T) {
	f := newFakeHub()
	f.devices = []Device{
		{ID: "mac", Name: "Mac", Online: true, Reachable: true, ClaudeVersion: "2.1.0"},
		{ID: "mini", Name: "Mini"},
		{ID: "box", Name: "Box", Online: true, Reachable: true},
	}
	f.sessions["mac"], f.sessions["box"] = nil, nil // the computers that answer
	f.zshrc = map[string][]proto.Launcher{"mac": {{Name: "codex", Agent: "codex", Source: "zshrc"}, {Name: "agy", Agent: "agy", Source: "zshrc"}}}
	f.hello.PublicURL = "https://hub.example.com"
	s := newTestService(t, f)
	s.devs = &resourceDevs{fleetDevs: newFleetDevs(), machines: map[string]*proto.Machine{"mac": {}, "mini": {}, "box": {}}}
	s.controls = &controlsExt{controls: map[string]extwire.MachineControl{
		"mac":  {ComputerUse: "auto", Driver: "lcu", Browser: true, Reported: true, ScreenSharing: true, ScreenPermission: "missing", ScreenAsked: true},
		"mini": {Browser: true, Reported: true, ScreenSharing: true, ScreenPermission: "granted"},
	}}
	text, err := s.toolMachinesList(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Machines []machineFacts `json:"machines"`
	}
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatal(err)
	}
	mac, mini, box := out.Machines[0], out.Machines[1], out.Machines[2]
	if names, _ := json.Marshal(mac.Launchers.Value); string(names) != `["claude","codex","agy"]` {
		t.Fatalf("the Mac's launchers: %s", text)
	}
	c := mac.Controls
	if c == nil || c.ComputerUse != "lcu" || !c.Browser || c.LiveScreen.Value != "https://hub.example.com/screen/mac" ||
		c.PersonaScreen != "missing_after_ask" || !strings.Contains(c.AllowIn, "Screen & System Audio Recording › Persona Screen") {
		t.Fatalf("the Mac's controls: %s", text)
	}
	c = mini.Controls
	if mini.Launchers.Reason != "connection_not_available" || c == nil || c.ComputerUse != "off" || !c.Browser ||
		c.LiveScreen.Reason != "offline" || c.PersonaScreen != "granted" || c.AllowIn != "" {
		t.Fatalf("a Mac away with the browser on: %s", text)
	}
	if box.Launchers.Reason != "launchers_not_listed" || box.Controls != nil || strings.Count(text, `"controls"`) != 2 {
		t.Fatalf("a computer without either: %s", text)
	}
}

type androidReplayStore struct {
	memStore
	mcpsources.Store
	brick managerstore.ExtensionBrick
}

func (s *androidReplayStore) ExtensionBrick(_ context.Context, kind, id string) (managerstore.ExtensionBrick, bool, error) {
	return s.brick, kind == managerstore.BrickSource && id == nodeproto.AndroidSource, nil
}

type androidReplayDevices struct{ *fleetDevs }

func (d *androidReplayDevices) NodeAnnounced(machine, capability string) bool {
	return machine != "older" && capability == nodeproto.AndroidMCP
}

type androidReplayExecutor struct{ locked bool }

func (e androidReplayExecutor) LookPath(name string) (string, error) {
	if filepath.IsAbs(name) {
		return "", os.ErrNotExist
	}
	return "/bin/" + name, nil
}

func (e androidReplayExecutor) Output(_ context.Context, cmd androidmcp.Command) ([]byte, error) {
	switch {
	case slices.Equal(cmd.Args, []string{"--version"}):
		return []byte("v22.12.0\n"), nil
	case slices.Equal(cmd.Args, []string{"devices", "-l"}):
		return []byte("List of devices attached\nphone device usb:1-1\n"), nil
	case len(cmd.Args) == 4 && cmd.Args[2] == "shell":
		return []byte(fmt.Sprintf("Synthetic Phone\n KeyguardServiceDelegate\n  showing=%t\n", e.locked)), nil
	default:
		return nil, fmt.Errorf("unexpected Android probe: %+v", cmd)
	}
}

func (e androidReplayExecutor) Start(context.Context, androidmcp.Command) (io.ReadWriteCloser, error) {
	return nil, errors.New("a status probe must not start MCP")
}

type androidReplayClock struct{}

func (androidReplayClock) WithTimeout(ctx context.Context, _ time.Duration) (context.Context, context.CancelFunc) {
	return context.WithCancel(ctx)
}

func TestMachinesListReplaysOnlyEnabledUnreadyAndroidFacts(t *testing.T) {
	f := newFakeHub()
	devs := &androidReplayDevices{newFleetDevs()}
	for _, id := range []string{"ready", "locked", "disabled", "older"} {
		f.devices = append(f.devices, Device{ID: id, Name: id, Online: true, Reachable: true})
		f.sessions[id] = nil
		node := androidmcp.New(androidmcp.Dependencies{Home: t.TempDir(), Clock: androidReplayClock{}, Executor: androidReplayExecutor{locked: id == "locked"}})
		devs.add(id, id).call = func(method string, raw json.RawMessage) (any, error) {
			if method == nodeproto.AndroidStatus {
				return node.Handle(t.Context(), raw)
			}
			return nil, nil
		}
	}
	body := `{"id":"android","transport":"builtin","machines":["ready","locked","older"]}`
	digest := managerstore.BrickDigest(body)
	st := &androidReplayStore{brick: managerstore.ExtensionBrick{Body: body, Digest: digest, ApprovedDigest: digest}}
	s := newServiceOn(t, f, st)
	s.devs = devs
	text, err := s.toolMachinesList(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	var out struct {
		Machines []machineFacts `json:"machines"`
	}
	if err := json.Unmarshal([]byte(text), &out); err != nil {
		t.Fatal(err)
	}
	for _, machine := range out.Machines {
		calls := devs.callsTo(machine.ID, nodeproto.AndroidStatus)
		switch machine.ID {
		case "ready":
			if machine.Android != "" || len(calls) != 1 {
				t.Fatalf("ready phone = %q, probes = %d", machine.Android, len(calls))
			}
		case "locked":
			if machine.Android != proto.AndroidLocked || len(calls) != 1 {
				t.Fatalf("locked phone = %q, probes = %d", machine.Android, len(calls))
			}
		default:
			if machine.Android != "" || len(calls) != 0 {
				t.Fatalf("%s: status = %q, probes = %d", machine.ID, machine.Android, len(calls))
			}
		}
	}
	if len(out.Machines) != 4 || strings.Count(text, `"android"`) != 1 {
		t.Fatalf("Android facts in machines_list: %s", text)
	}
}
