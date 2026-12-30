package assistant

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// The errors seen on broken machines (placeholders for the machines; the texts as the CLIs and gateways wrote them).
func TestClassifyLauncherError(t *testing.T) {
	for text, want := range map[string]string{
		`API Error: 400 {"error":{"message":"Bare Claude model name cannot be routed"}}`: errKindModelRoute,
		`API Error: 400 no account match for model speech_o50`:                           errKindModelRoute,
		`API Error: 503 no eligible upstream account is currently available`:             errKindUpstream,
		`API Error: 503 no eligible upstream account for model claude-sonnet-4-5`:        errKindUpstream,
		`session.start: context deadline exceeded`:                                       errKindOther, // a deadline is its producer's to say (launcherdiag.Of)
		`90 秒内没有回答`:                                                                     errKindTimeout,
		`API Error: 401 {"error":"invalid or missing API key"}`:                         errKindAuth,
		`Not logged in · Please run /login`:                                             errKindAuth,
		"`model_provider = \"acme\"` requires Acme auth. Please run `acme auth login`":  errKindAuth,
		`ERROR codex_models_manager: No Acme auth token available for Acme model fetch`: errKindAuth,
		`error: unknown option '--plugin-dir'`:                                          errKindCLIOutdated,
		`Claude Code version 2.0.1 is no longer supported, please update`:               errKindCLIOutdated,
		`Claude Code 还没完成首次引导（hasCompletedOnboarding 未置为 true）：请在这台机器的终端里运行一次 claude`:                                                                             errKindOnboarding,
		`claude did not become ready within 1m0s of starting: this machine's Claude Code has not completed its first-run setup (hasCompletedOnboarding is unset)`: errKindOnboarding,
		// Words alone name none of the structured classes: a missing program, a proxy, a sign-in or a profile is
		// its producer's to say (launcherdiag.Of).
		`zsh: command not found: work`:                  errKindOther,
		`proxyconnect tcp: connection refused`:          errKindOther,
		`HTTP 502 connecting to localhost`:              errKindOther,
		`HTTP 502`:                                      errKindOther,
		`HTTP 409`:                                      errKindOther,
		`HTTP 409 not_logged_in`:                        errKindOther,
		`launcher_profile_auth: sign-in is unavailable`: errKindOther,
	} {
		if got := classifyLauncherError(text); got != want {
			t.Errorf("%q: %s, want %s", text, got, want)
		}
	}
}

// launcherHealthHub is a hub with three machines (the assistant's "server", a broken "l4", a healthy "box") that all run the
// launcher "work", which model settings › Agents starts with.
func launcherHealthHub(t *testing.T) (*Service, *fakeHub) {
	return launcherHealthHubOn(t, newTestService)
}

// launcherHealthHubOn is launcherHealthHub with the service made by mk (newStorelessService keeps plans in memory;
// with no database the model settings stay as it is, so tasks name the launcher).
func launcherHealthHubOn(t *testing.T, mk func(*testing.T, *fakeHub) *Service) (*Service, *fakeHub) {
	t.Helper()
	f := newFakeHub().withMachine()
	f.sessions["l4"], f.sessions["box"] = nil, nil
	f.devices = []Device{
		{ID: "server", Name: "server", Home: "/home/me", Online: true, Reachable: true},
		{ID: "l4", Name: "l4", Home: "/home/me", SSHHost: "l4-ssh", Online: true, Reachable: true},
		{ID: "box", Name: "box", Home: "/Users/me", Online: true, Reachable: true},
	}
	f.launcherList = []proto.Launcher{{Name: "work"}}
	f.checks = map[string]proto.LauncherCheck{
		"l4/work": {Agent: "claude", Error: `API Error: 400 Bare Claude model name cannot be routed`},
	}
	s := mk(t, f)
	if s.store() != nil {
		setModel(t, s, "agent.new", ModelBinding{Provider: "launcher.work"})
	}
	return s, f
}

func healthState(s *Service, machine, launcher string) LauncherHealth {
	r, _ := s.launcherHealth(context.Background(), machine, launcher)
	return r
}

func TestExplicitLauncherHealthCheckAndDetour(t *testing.T) {
	s, f := launcherHealthHub(t)
	f.checks["server/work"] = proto.LauncherCheck{Error: "90 秒内没有回答"} // a first timeout: not repaired yet, not used either
	ctx := context.Background()
	postJSON(t, s, "/api/v1/launchers/health/check")
	r := healthState(s, "l4", "work")
	if r.State != healthFailing || r.Kind != errKindModelRoute || r.Source != "check" {
		t.Fatalf("l4: %+v", r)
	}
	if ok := healthState(s, "box", "work"); ok.State != healthOK || ok.Model != "m" {
		t.Fatalf("box: %+v", ok)
	}
	if r := healthState(s, "server", "work"); r.State != healthFailing || r.Kind != errKindTimeout || len(f.starts) != 0 {
		t.Fatalf("server: %+v (starts %v)", r, f.starts)
	}
	if len(f.pushes) != 0 {
		t.Fatalf("pushed: %+v", f.pushes)
	}

	list := s.describeAgents(ctx, "all", "", "")
	if !strings.Contains(list, "machine=l4 launcher=work · failing · model_route") || !strings.Contains(list, "machine=server launcher=work · failing · timeout") ||
		strings.Contains(list, "machine=box") {
		t.Fatalf("agents_list:\n%s", list)
	}
	if alt, _, moved := s.healthDetour(ctx, f.devices[1], "work", ""); !moved || alt.ID != "box" {
		t.Fatalf("detour: moved=%v alt=%s", moved, alt.ID)
	}
	// `work` is the configured default, so it stays with its blocked record: the next Start uses it.
	var kept struct {
		Launchers []launcherWithHealth `json:"launchers"`
	}
	if err := json.Unmarshal(getJSON(t, s, "/api/v1/machines/l4/launchers"), &kept); err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(kept.Launchers, func(l launcherWithHealth) bool { return l.Name == "work" })
	if i < 0 || kept.Launchers[i].Health == nil || kept.Launchers[i].Health.State != healthFailing {
		t.Fatalf("the configured default lost its reason: %+v", kept.Launchers)
	}
	if body := getJSON(t, s, "/api/v1/launchers/health?state=failing"); !strings.Contains(string(body), `"machine":"l4"`) || strings.Contains(string(body), `"machine":"box"`) {
		t.Fatalf("health: %s", body)
	}

	// Fixed by hand: the next check (forced here) makes it usable again, and the picker offers it again.
	delete(f.checks, "l4/work")
	postJSON(t, s, "/api/v1/launchers/health/check?machine=l4&launcher=work")
	if r := healthState(s, "l4", "work"); r.State != healthOK || r.BlockedReason != "" || r.Fails != 0 {
		t.Fatalf("after the fix: %+v", r)
	}
	if names := launcherNamesAt(t, s, "/api/v1/machines/l4/launchers"); !slices.Contains(names, "work") {
		t.Fatalf("picker still hides the fixed launcher: %v", names)
	}
}

// pointDefaultAt makes name the launcher Model settings › Agents runs with no pick, and makes sure the machine lists
// it: every other launcher is then one the pickers may hide.
func pointDefaultAt(t *testing.T, s *Service, f *fakeHub, name string) {
	t.Helper()
	f.mu.Lock()
	if !slices.ContainsFunc(f.launcherList, func(l proto.Launcher) bool { return l.Name == name }) {
		f.launcherList = append(f.launcherList, proto.Launcher{Name: name})
	}
	f.mu.Unlock()
	setModel(t, s, "agent.new", ModelBinding{Provider: "launcher." + name})
}

// New Agent keeps an installed, non-default launcher while its latest check fails.
func TestAgentPickerKeepsAFailedLauncherThatIsNotTheDefault(t *testing.T) {
	s, f := launcherHealthHub(t)
	pointDefaultAt(t, s, f, "other")
	f.mu.Lock()
	f.checks["l4/work"] = proto.LauncherCheck{Error: `API Error: 401 invalid api key`}
	f.mu.Unlock()
	postJSON(t, s, "/api/v1/launchers/health/check")
	var body struct {
		Launchers []launcherWithHealth
	}
	if err := json.Unmarshal(getJSON(t, s, "/api/v1/machines/l4/launchers"), &body); err != nil {
		t.Fatal(err)
	}
	i := slices.IndexFunc(body.Launchers, func(l launcherWithHealth) bool { return l.Name == "work" })
	if i < 0 || body.Launchers[i].Health == nil || body.Launchers[i].Health.State != healthFailing || body.Launchers[i].Health.Kind != errKindAuth {
		t.Fatalf("picker lost the failed launcher or its health: %+v", body.Launchers)
	}
	delete(f.checks, "l4/work")
	postJSON(t, s, "/api/v1/launchers/health/check?machine=l4&launcher=work")
	if names := launcherNamesAt(t, s, "/api/v1/machines/l4/launchers"); !slices.Contains(names, "work") {
		t.Fatalf("picker still hides the launcher that works again: %v", names)
	}
}

// launcherNamesAt is what GET path offers, in order.
func launcherNamesAt(t *testing.T, s *Service, path string) []string {
	t.Helper()
	var body struct {
		Launchers []launcherWithHealth `json:"launchers"`
	}
	raw := getJSON(t, s, path)
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("%s: %v", path, err)
	}
	names := make([]string, 0, len(body.Launchers))
	for _, l := range body.Launchers {
		names = append(names, l.Name)
	}
	return names
}

// A launcher never checked is offered as before (#4437): no result is not a failure, and the checks are off unless the
// manager turns them on.
func TestLauncherPickerKeepsWhatWasNeverChecked(t *testing.T) {
	s, f := launcherHealthHub(t)
	f.mu.Lock()
	f.launcherList = append(f.launcherList, proto.Launcher{Name: "fresh"})
	f.mu.Unlock()
	// No round yet: nothing has a record, and none is hidden.
	if names := launcherNamesAt(t, s, "/api/v1/machines/server/launchers"); !slices.Contains(names, "fresh") {
		t.Fatalf("picker hides a launcher never checked: %v", names)
	}
	if r, ok := s.launcherHealth(context.Background(), "server", "fresh"); ok {
		t.Fatalf("never checked, yet a record: %+v", r)
	}
}

// A health store that cannot be read hides nothing: the records are read lazily, so a hub that just restarted (or a
// database that is briefly away) must not empty the pickers (#4437).
func TestLauncherPickerHidesNothingWhenTheRecordsCannotBeRead(t *testing.T) {
	st := &memStore{}
	s, f := launcherHealthHubOn(t, func(t *testing.T, f *fakeHub) *Service { return newServiceOn(t, f, st) })
	pointDefaultAt(t, s, f, "other")
	f.checks["l4/work"] = proto.LauncherCheck{Error: `API Error: 400 Bare Claude model name cannot be routed`}
	postJSON(t, s, "/api/v1/launchers/health/check")
	if names := launcherNamesAt(t, s, "/api/v1/machines/l4/launchers"); !slices.Contains(names, "work") {
		t.Fatalf("picker lost a launcher with known health: %v", names)
	}

	st.failKey(launchersHealthKey, errors.New("database is restarting"))
	restarted, rf := launcherHealthHubOn(t, func(t *testing.T, f *fakeHub) *Service { return newServiceOn(t, f, st) })
	pointDefaultAt(t, restarted, rf, "other") // the fixture's own creation pointed it back at work
	if names := launcherNamesAt(t, restarted, "/api/v1/machines/l4/launchers"); !slices.Contains(names, "work") {
		t.Fatalf("an unreadable store hid the launcher: %v", names)
	}
}

// A managed provider whose setting cannot be read is not a launcher that was deleted: a message must not be refused as
// launcher_missing on a failed read (#4437).
func TestUnreadableProviderListIsNotALauncherDeletion(t *testing.T) {
	st := &memStore{}
	f := newFakeHub().withMachine()
	f.launcherList = []proto.Launcher{{Name: "work"}}
	s := newServiceOn(t, f, st)
	ctx := context.Background()
	if err := s.putSetting(ctx, launchersManagedKey, []storedLauncher{{Name: "gw", BaseURL: "http://127.0.0.1:1", Model: "m"}}); err != nil {
		t.Fatal(err)
	}
	if _, state := s.readinessLauncher(ctx, "server", "gw"); state != launcherThere {
		t.Fatalf("a configured managed launcher is not seen: %d", state)
	}
	st.failKey(launchersManagedKey, errors.New("database is restarting"))
	if _, state := s.readinessLauncher(ctx, "server", "gw"); state != launcherUnknownHere {
		t.Fatalf("an unreadable provider list was read as a deletion: %d", state)
	}
}

// The launcher the configuration runs with no pick stays listed even when its latest check failed, with its record:
// the next start will use it, and the form must be able to say why it may fail instead of going silent (#4437).
func TestPickerKeepsTheConfiguredDefaultWithItsReason(t *testing.T) {
	s, f := launcherHealthHub(t)
	f.launcherList = append(f.launcherList, proto.Launcher{Name: "claude", Agent: "claude", Source: "path"})
	setModel(t, s, "assistant", ModelBinding{Provider: "launcher.claude"})
	postJSON(t, s, "/api/v1/launchers/health/check")
	var body struct {
		Launchers []launcherWithHealth `json:"launchers"`
		Default   map[string]string    `json:"default"`
	}
	raw := getJSON(t, s, "/api/v1/machines/l4/launchers")
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	if body.Default["provider"] != "work" {
		t.Fatalf("the fixture's default is not work: %s", raw)
	}
	var kept *launcherWithHealth
	for i, l := range body.Launchers {
		if l.Name == "work" {
			kept = &body.Launchers[i]
		}
	}
	if kept == nil || kept.Health == nil || kept.Health.State != healthFailing || kept.Health.Kind != errKindModelRoute {
		t.Fatalf("the configured default lost its reason: %s", raw)
	}
	// An explicit retry is available even when another launcher is the default.
	if names := launcherNamesAt(t, s, "/api/v1/machines/l4/launchers?purpose=assistant"); !slices.Contains(names, "claude") || !slices.Contains(names, "work") {
		t.Fatalf("assistant launchers = %v, want claude and work", names)
	}
}

// A start that fails counts against the launcher there (a check follows to confirm); a dropped link does not.
func TestLauncherHealthRecordsFailedStarts(t *testing.T) {
	s, f := launcherHealthHub(t)
	delete(f.checks, "l4/work")
	f.checks["box/work"] = proto.LauncherCheck{Error: "90 秒内没有回答"}
	f.failStart = errors.New("session.start: context deadline exceeded")
	ctx := context.Background()
	s.recordStartFailure(ctx, "box", "work", errors.New("session.start: context deadline exceeded"))
	// The node's uncoded words name no class: it counts as a failure of the launcher all the same.
	if r := healthState(s, "box", "work"); r.State != healthFailing || r.Source != healthSourceStart || r.Kind != errKindOther || r.Fails != 1 {
		t.Fatalf("%+v", r)
	}
	if len(f.checked) != 0 || len(f.starts) != 0 {
		t.Fatalf("start failure launched a check or repair: %v %v", f.checked, f.starts)
	}
	s.recordStartFailure(ctx, "l4", "work", fmt.Errorf("session.start: %w", rpc.ErrClosed))
	if _, ok := s.launcherHealth(ctx, "l4", "work"); ok {
		t.Fatal("a dropped link counted")
	}
}

func TestSessionStartConflictExpiresAndSuccessfulRetryClearsIt(t *testing.T) {
	s, f := launcherHealthRuntimeHub(t)
	ctx := t.Context()
	const machine, launcher = "server", "agy"
	const conflict = "agy StartCascade: unknown: created trajectory: its database was initialized by another opener"
	fail := func() {
		s.StartEnded(ctx, StartEnded{MachineID: machine, Launcher: launcher, Error: conflict})
	}
	fail()
	if r := healthState(s, machine, launcher); r.State != healthFailing || r.Kind != errKindOther || r.Fails != 1 || !r.Unusable(time.Now()) {
		t.Fatalf("startup conflict was not recorded: %+v", r)
	}

	editHealth(t, s, machine, launcher, func(r *LauncherHealth) {
		r.CheckedAt = time.Now().Add(-5 * time.Minute)
	})
	if _, bad := s.launcherUnusable(ctx, machine, launcher); bad {
		t.Fatal("the startup conflict remained active past its TTL")
	}
	if body := getJSON(t, s, "/api/v1/launchers/health?machine=server"); strings.Contains(string(body), conflict) {
		t.Fatalf("expired failure remained in the active health view: %s", body)
	}
	fail()
	s.StartEnded(ctx, StartEnded{MachineID: machine, Launcher: launcher, OK: true})
	if r := healthState(s, machine, launcher); r.State != healthOK || r.Fails != 0 || r.Error != "" {
		t.Fatalf("explicit start did not clear the startup conflict: %+v", r)
	}
	fail()
	s.followStarts(ctx, DeviceSessions{MachineID: machine, Sessions: []proto.Session{{SessionID: "retry", Launcher: launcher, Starting: true}}})
	s.followStarts(ctx, DeviceSessions{MachineID: machine, Sessions: []proto.Session{{SessionID: "retry", Launcher: launcher}}})
	if r := healthState(s, machine, launcher); r.State != healthOK || r.Fails != 0 {
		t.Fatalf("async start did not clear the startup conflict: %+v", r)
	}
	if len(f.checked) != 0 {
		t.Fatalf("start recovery ran a background launcher check: %v", f.checked)
	}
}

// A task planned on a machine whose launcher does not work there is put on one where it does, and says why.
func TestLauncherHealthMovesPlannedTasks(t *testing.T) {
	s, f := launcherHealthHubOn(t, newStorelessService)
	f.checks["server/work"] = proto.LauncherCheck{Error: "90 秒内没有回答"}
	ctx := context.Background()
	postJSON(t, s, "/api/v1/launchers/health/check")
	res, err := s.planTasksIn(ctx, "conv9", PlanTask{Title: "修 CI", Prompt: "修 CI", Machine: "l4", Cwd: "~/code/app", Launcher: "work",
		Permission: "bypassPermissions", MachinePolicy: machineFlexible})
	if err != nil {
		t.Fatal(err)
	}
	id := regexp.MustCompile(`plan_[0-9a-f]+`).FindString(res)
	p, err := s.loadPlan(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	if task := p.Tasks[0]; task.Machine != "box" || task.Cwd != "/Users/me/code/app" || !strings.Contains(task.Why, "failed its health check on l4") {
		t.Fatalf("task: %+v", task)
	}
}

func getJSON(t *testing.T, s *Service, path string) []byte {
	t.Helper()
	w := serve(s, "GET", path, "")
	if w.Code != 200 {
		t.Fatalf("GET %s: %d %s", path, w.Code, w.Body)
	}
	return w.Body.Bytes()
}

func postJSON(t *testing.T, s *Service, path string) []byte {
	t.Helper()
	w := serve(s, "POST", path, "")
	if w.Code != 200 {
		t.Fatalf("POST %s: %d %s", path, w.Code, w.Body)
	}
	return w.Body.Bytes()
}

// A start the node turned down before running the launcher (a directory that is not there, a coded refusal of the
// request) says nothing about the launcher: it is not recorded, and a planned task is not moved off the machine for it
// (#3790). A failure of the run itself, or the machine not able to run it now, still counts.
func TestLauncherHealthIgnoresRefusedStarts(t *testing.T) {
	s, f := launcherHealthHubOn(t, newStorelessService)
	delete(f.checks, "l4/work")
	ctx := context.Background()
	for _, err := range []error{
		&rpc.Error{Message: "directory /home/me/nope does not exist"},
		fmt.Errorf("session.start: %w", &rpc.Error{Message: `unknown permission mode "yolo"`}),
		&rpc.Error{Message: "invalid model"},
		&rpc.Error{Code: "draining"},
		&rpc.Error{Code: "codex_needs_prompt", Message: "新建 Codex 会话要连第一条消息一起发"},
		&rpc.Error{Code: proto.CodeNodeOutdated, Message: "node too old"},
		&rpc.Error{Code: "ultracode_unsupported", Message: "Claude Code 版本太旧"},
		&rpc.Error{Code: "readonly_unsupported", Message: "This launcher cannot enforce read-only mode"},
		&rpc.Error{Code: proto.CodeNoFolder, Message: "The folder /home/me/nope doesn't exist"},
		&rpc.Error{Code: proto.CodeWorkdirGone, Message: "The original working directory was removed"},
		&rpc.Error{Code: proto.CodeDirectoryUntypable, Message: "a directory name with a tab"},
	} {
		s.recordStartFailure(ctx, "l4", "work", err)
		if r, ok := s.launcherHealth(ctx, "l4", "work"); ok {
			t.Fatalf("%v counted against the launcher: %+v", err, r)
		}
	}
	for _, err := range []error{
		&rpc.Error{Message: "wait for claude session: context deadline exceeded"},
		&rpc.Error{Code: "engine_missing", Message: "herdr is not running"},
		&rpc.Error{Code: "runtime_away", Message: "runtime not connected"},
		errors.New("session.start: context deadline exceeded"),
	} {
		if startRefused(err) {
			t.Fatalf("%v read as a refused request", err)
		}
	}

	f.mu.Lock()
	f.failStart = &rpc.Error{Message: "directory /home/me/nope does not exist"}
	f.mu.Unlock()
	task := PlanTask{Title: "修 CI", Prompt: "修 CI", Machine: "l4", Cwd: "/home/me/nope", Launcher: "work", Permission: "bypassPermissions"}
	todo, err := s.createTodo(ctx, task.Title, task.Prompt, "conv1", "plan_x")
	if err != nil {
		t.Fatal(err)
	}
	flexible := task // one on a to-do that another machine could take
	flexible.TodoID, flexible.MachinePolicy = todo.ID, machineFlexible
	for i, task := range []PlanTask{task, flexible} {
		s.startPlanTask("plan_x", "conv1", 0, task, false)
		starts := taskStartMachines(f)
		f.mu.Lock()
		checked := len(f.checked)
		f.mu.Unlock()
		if len(starts) != i+1 || starts[i] != "l4" || checked != 0 {
			t.Fatalf("a bad directory was retried elsewhere or checked: starts %v, checks %d", starts, checked)
		}
		if r, ok := s.launcherHealth(ctx, "l4", "work"); ok {
			t.Fatalf("recorded: %+v", r)
		}
	}
}

// The main chat keeps installed launchers and their actionable failures.
func TestMainChatPickerKeepsFailedLaunchers(t *testing.T) {
	s, f := launcherHealthHub(t)
	pointDefaultAt(t, s, f, "other")
	setModel(t, s, "assistant", ModelBinding{Provider: "launcher.other"})
	postJSON(t, s, "/api/v1/launchers/health/check")
	const main = "/api/v1/machines/l4/launchers?purpose=assistant"
	if names := launcherNamesAt(t, s, main); !slices.Contains(names, "work") {
		t.Fatalf("the main chat hid the launcher that failed: %v", names)
	}
	delete(f.checks, "l4/work")
	postJSON(t, s, "/api/v1/launchers/health/check?machine=l4&launcher=work")
	if names := launcherNamesAt(t, s, main); !slices.Contains(names, "work") {
		t.Fatalf("the main chat's menu still hides the fixed launcher: %v", names)
	}
}
