package assistant

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/launchpolicy"
)

// The owner's launch policy over task starts (launchpolicy.Rules, Settings.LaunchPolicy): a temporary default tier
// or model, and the scope of each computer.

func setLaunchPolicy(t *testing.T, s *Service, r *launchpolicy.Rules) {
	t.Helper()
	setSettings(t, s, func(v *Settings) { v.LaunchPolicy = r })
}

// A task that names nothing starts on the temporary default while it holds, says so in its why, and does not keep
// it as its own pick; once it has expired the next start is the profile's default again.
func TestATemporaryDefaultTierRunsUntilItExpires(t *testing.T) {
	s, f := defaultsHub(t)
	ctx := context.Background()
	expires := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	setLaunchPolicy(t, s, &launchpolicy.Rules{Default: &launchpolicy.Default{Tier: "plain", ExpiresAt: &expires}})
	task := defaultsTask()
	if _, _, err := s.startTaskAgent(ctx, &task, false); err != nil {
		t.Fatal(err)
	}
	if st := startsOf(f)[0]; st["launcher"] != "claude" || st["model"] != "claude-plain" {
		t.Fatalf("the temporary default did not run: %v", st)
	}
	if task.Tier != "plain" || !strings.Contains(task.Why, "launch policy: tier plain until "+expires.Format(time.RFC3339)) {
		t.Fatalf("the task does not say what it runs on and why: tier %q why %q", task.Tier, task.Why)
	}
	if kept := task.storedLaunch(); kept.tier != "" || kept.launcher != "" || kept.model != "" {
		t.Fatalf("the temporary default was stored as the task's own pick: %+v", kept)
	}

	past := time.Now().Add(-time.Minute)
	setLaunchPolicy(t, s, &launchpolicy.Rules{Default: &launchpolicy.Default{Tier: "plain", ExpiresAt: &past}})
	again := defaultsTask()
	if _, _, err := s.startTaskAgent(ctx, &again, false); err != nil {
		t.Fatal(err)
	}
	if st := startsOf(f)[1]; st["launcher"] != "gateway" || st["model"] != "gw-model" || again.Tier != "" {
		t.Fatalf("an expired default still ran: %v (tier %q)", st, again.Tier)
	}
}

// A model as the temporary default fills only the model; the profile's default launcher runs it.
func TestATemporaryDefaultModel(t *testing.T) {
	s, f := defaultsHub(t)
	setLaunchPolicy(t, s, &launchpolicy.Rules{Default: &launchpolicy.Default{Model: "gw-special"}})
	task := defaultsTask()
	if _, _, err := s.startTaskAgent(context.Background(), &task, false); err != nil {
		t.Fatal(err)
	}
	if st := startsOf(f)[0]; st["launcher"] != "gateway" || st["model"] != "gw-special" {
		t.Fatalf("start = %v", st)
	}
}

// Strongest first: what the caller named, then a start-defaults preset, then the temporary default.
func TestTheCallersPickAndAPresetWinOverTheTemporaryDefault(t *testing.T) {
	policy := &launchpolicy.Rules{Default: &launchpolicy.Default{Tier: "plain"}}
	s, f := defaultsHub(t)
	setLaunchPolicy(t, s, policy)
	named := defaultsTask()
	named.Tier = "quick"
	if _, _, err := s.startTaskAgent(context.Background(), &named, false); err != nil {
		t.Fatal(err)
	}
	if st := startsOf(f)[0]; st["model"] != "gw-quick" || strings.Contains(named.Why, "launch policy") {
		t.Fatalf("the caller's tier lost to the temporary default: %v (why %q)", st, named.Why)
	}

	s, f = defaultsHub(t)
	setLaunchPolicy(t, s, policy)
	stubStartDefaults(s, func(StartFacts) (StartDefaults, bool) {
		return StartDefaults{Presets: []PresetChoice{{Name: "deep"}}}, true
	})
	preset := defaultsTask()
	if _, _, err := s.startTaskAgent(context.Background(), &preset, false); err != nil {
		t.Fatal(err)
	}
	if st := startsOf(f)[0]; st["model"] != "gw-deep" || strings.Contains(preset.Why, "launch policy") {
		t.Fatalf("a start-defaults preset lost to the temporary default: %v (why %q)", st, preset.Why)
	}
}

// A default naming a tier the profile in use lacks is passed over, said in the why, rather than failing every start.
func TestATemporaryDefaultOnAMissingTierIsPassedOver(t *testing.T) {
	s, f := defaultsHub(t)
	setLaunchPolicy(t, s, &launchpolicy.Rules{Default: &launchpolicy.Default{Tier: "gone"}})
	task := defaultsTask()
	if _, _, err := s.startTaskAgent(context.Background(), &task, false); err != nil {
		t.Fatal(err)
	}
	if st := startsOf(f)[0]; st["launcher"] != "gateway" || st["model"] != "gw-model" || task.Tier != "" {
		t.Fatalf("start = %v (tier %q)", st, task.Tier)
	}
	if !strings.Contains(task.Why, "launch policy passed over") {
		t.Fatalf("why %q", task.Why)
	}
}

// task_plan refuses work a computer's scope does not take, with the reason; work inside it is planned.
func TestTaskPlanRefusesWorkOutsideAComputersScope(t *testing.T) {
	s, f := defaultsHub(t)
	ctx := context.Background()
	setLaunchPolicy(t, s, &launchpolicy.Rules{Machines: map[string]launchpolicy.Scope{
		"box": {AllowCwd: []string{"~/code"}, DenyCwd: []string{"~/code/private"}},
	}})
	plan := func(cwd string) error {
		t.Helper()
		task := defaultsTask()
		task.Cwd = cwd
		_, err := s.planTasksIn(ctx, "conv9", task)
		return err
	}
	for _, cwd := range []string{"/tmp/elsewhere", "~/code/private/app"} {
		err := plan(cwd)
		if err == nil || !strings.Contains(err.Error(), "task 1: ") || !strings.Contains(err.Error(), "box") {
			t.Fatalf("%s: task_plan: %v", cwd, err)
		}
	}
	if starts := startsOf(f); len(starts) != 0 {
		t.Fatalf("a refused task started: %v", starts)
	}
	if err := plan("~/code/app"); err != nil {
		t.Fatalf("work inside the scope was refused: %v", err)
	}
}

// The scope is checked again before each start (a policy written after the plan), on the computer the task landed
// on; a computer without a scope and a resolved workspace are left alone.
func TestATaskStartIsHeldToTheComputersScope(t *testing.T) {
	s, f := defaultsHub(t)
	ctx := context.Background()
	setLaunchPolicy(t, s, &launchpolicy.Rules{Machines: map[string]launchpolicy.Scope{
		"box": {DenyTags: []string{"writable"}},
	}})
	task := defaultsTask()
	if _, _, err := s.startTaskAgent(ctx, &task, false); err == nil || !strings.Contains(err.Error(), "writable") {
		t.Fatalf("start: %v", err)
	}
	if starts := startsOf(f); len(starts) != 0 {
		t.Fatalf("a refused task started: %v", starts)
	}
	inWorkspace := defaultsTask()
	inWorkspace.WorkspaceResolved = &TaskWorkspaceResolved{Machine: "box", Path: inWorkspace.Cwd}
	if _, _, err := s.startTaskAgent(ctx, &inWorkspace, false); err != nil {
		t.Fatalf("a resolved workspace (checked as planned) was refused: %v", err)
	}
	setLaunchPolicy(t, s, &launchpolicy.Rules{Machines: map[string]launchpolicy.Scope{"l4": {DenyTags: []string{"writable"}}}})
	plain := defaultsTask()
	if _, _, err := s.startTaskAgent(ctx, &plain, false); err != nil {
		t.Fatalf("a computer without a scope refused: %v", err)
	}
	if starts := startsOf(f); len(starts) != 2 {
		t.Fatalf("starts = %v", starts)
	}
}

// The policy is written with full credentials, checked strictly, cleared by an empty object and hidden from an
// extension's read of the general settings.
func TestTheLaunchPolicyIsCheckedOnWrite(t *testing.T) {
	s, _ := defaultsHub(t)
	put := func(body string) (int, string) {
		rec := httptest.NewRecorder()
		s.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/v1/assistant", strings.NewReader(body)))
		return rec.Code, rec.Body.String()
	}
	for _, bad := range []string{
		`{"launch_policy":{"default":{"tier":"plain","expires_at":"2000-01-01T00:00:00Z"}}}`,
		`{"launch_policy":{"machines":{"box":{"alow_cwd":["/work"]}}}}`,
		`{"launch_policy":{"machines":{"box":{"allow_cwd":["work"]}}}}`,
		`{"launch_policy":{"default":{"tier":"plain","model":"m"}}}`,
	} {
		if code, body := put(bad); code != http.StatusBadRequest || !strings.Contains(body, "launch_policy") {
			t.Fatalf("%s: %d %s", bad, code, body)
		}
	}
	if code, body := put(`{"launch_policy":{"default":{"tier":"plain"},"machines":{"box":{"allow_cwd":["~/code"]}}}}`); code != http.StatusOK {
		t.Fatalf("a valid policy: %d %s", code, body)
	}
	if got := s.settings(context.Background()).LaunchPolicy; got == nil || got.Default.Tier != "plain" || got.Machines["box"].AllowCwd[0] != "~/code" {
		t.Fatalf("stored %+v", got)
	}
	if code, _ := put(`{"idle_close_hours":6}`); code != http.StatusOK || s.settings(context.Background()).LaunchPolicy == nil {
		t.Fatal("a write without the policy cleared it")
	}
	read := func(role string) string {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/api/v1/assistant", nil)
		if role != "" {
			req.Header.Set(RoleHeader, role)
			req.Header.Set(ExtensionHeader, "kit")
		}
		s.ServeHTTP(rec, req)
		return rec.Body.String()
	}
	if !strings.Contains(read(""), `"launch_policy"`) || strings.Contains(read(roleExtension), "launch_policy") {
		t.Fatal("the policy is not shown to the owner only")
	}
	if code, _ := put(`{"launch_policy":{}}`); code != http.StatusOK || s.settings(context.Background()).LaunchPolicy != nil {
		t.Fatal("an empty policy did not clear it")
	}
}

// machines_list exposes declarative per-machine machine_policy with private home prefixes redacted,
// and task_plan accepts machine_policy ("fixed"/"flexible") and enforces launcher allow/deny rules.
func TestMachinesListAndTaskPlanExposeAndEnforceMachinePolicy(t *testing.T) {
	s, f := defaultsHub(t)
	s.devs = &resourceDevs{fleetDevs: newFleetDevs()}
	for i := range f.devices {
		if f.devices[i].ID == "box" {
			f.devices[i].Home = "/home/demo"
		}
	}
	ctx := context.Background()
	setLaunchPolicy(t, s, &launchpolicy.Rules{
		Default: &launchpolicy.Default{Tier: "plain"},
		Machines: map[string]launchpolicy.Scope{
			"box": {
				AllowLaunchers: []string{"claude"},
				DenyLaunchers:  []string{"gateway"},
				AllowCwd:       []string{"/home/demo/code"},
				WorkspaceHint:  "keep work inside /home/demo/code",
			},
		},
	})
	raw, err := runJSON(t, s, "conv1", "machines_list", map[string]any{})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(raw, "/home/demo") {
		t.Fatalf("machines_list leaked raw home path: %s", raw)
	}
	for _, want := range []string{`"machine_policy"`, `"allow_launchers":["claude"]`, `"deny_launchers":["gateway"]`, `"allow_cwd":["~/code"]`, `"workspace_hint":"keep work inside ~/code"`, `"launch_policy_default"`} {
		if !strings.Contains(raw, want) {
			t.Fatalf("machines_list missing %s:\n%s", want, raw)
		}
	}
	// Default tier "quick" uses launcher "gateway" which box denies -> task_plan refuses it.
	denied := defaultsTask()
	denied.Cwd = "/home/demo/code/app"
	denied.Tier = "quick"
	denied.MachinePolicy = "flexible"
	if _, err := s.planTasksIn(ctx, "conv1", denied); err == nil || !strings.Contains(err.Error(), "gateway") {
		t.Fatalf("expected denied launcher refusal, got: %v", err)
	}
	// Tool call with machine_policy="flexible" and allowed tier "plain" (launcher "claude") succeeds. The schema no longer
	// offers the field, so an unknown value is refused where it is read.
	args := []byte(`{"tasks":[{"title":"Check","prompt":"Inspect","machine":"box","machine_policy":"flexible","cwd":"~/code/app","tier":"plain","done_when":["Done"]}]}`)
	unknown := []byte(strings.Replace(string(args), `"flexible"`, `"auto"`, 1))
	if res, err := s.toolTaskPlanFrom(ctx, "server", "conv1", unknown); err == nil || !strings.Contains(err.Error(), `unknown machine_policy "auto"`) {
		t.Fatalf("an unknown machine_policy: %v %s", err, resultText(res))
	}
	out, err := s.toolTaskPlanFrom(ctx, "server", "conv1", args)
	if err != nil {
		t.Fatalf("valid task_plan with machine_policy failed: %v", err)
	}
	if !strings.Contains(resultText(out), "Queued 1 task(s)") {
		t.Fatalf("unexpected receipt: %s", resultText(out))
	}
}
