package recovery

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// world is the main conversation's setup as the root keeps it: the saved bindings, the assistant's computer, the
// computers' nodes and what their launchers' checks answer, the notices written into the main conversation.
type world struct {
	mu        sync.Mutex
	settings  map[string]json.RawMessage
	bindings  map[string]assistantwire.ModelBinding
	revisions map[string]int64
	machine   string
	offline   map[string]bool
	has       map[string][]string // machine → its launchers
	failing   map[string]string   // machine/launcher → the check's status
	probes    []string
	notices   []string
	now       time.Time
}

func newWorld() *world {
	return &world{settings: map[string]json.RawMessage{}, revisions: map[string]int64{}, machine: "box", offline: map[string]bool{},
		bindings: map[string]assistantwire.ModelBinding{purposeDefault: {Provider: "launcher.claude", Model: "good-model", Effort: "high"}},
		has:      map[string][]string{"box": {"claude", "fast", "broken"}, "spare": {"claude"}, "bare": {"fast"}},
		failing:  map[string]string{"box/broken": "401"}, now: time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)}
}

func (w *world) Setting(_ context.Context, key string, v any) (bool, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	raw, ok := w.settings[key]
	if !ok {
		return false, nil
	}
	return true, json.Unmarshal(raw, v)
}

func (w *world) PutSetting(_ context.Context, key string, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.settings[key] = raw
	return nil
}

// tick moves the clock on: each step of a scenario happens after the one before.
func (w *world) tick() time.Time {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.now = w.now.Add(time.Minute)
	return w.now
}

func (w *world) domain() *Domain {
	return New(Dependencies{
		Store: func() Store { return w },
		Now: func() time.Time {
			w.mu.Lock()
			defer w.mu.Unlock()
			return w.now
		},
		Language: func(context.Context) i18n.Lang { return i18n.En },
		Binding: func(_ context.Context, id string) (assistantwire.ModelBinding, int64, error) {
			w.mu.Lock()
			defer w.mu.Unlock()
			return w.bindings[id], w.revisions[id], nil
		},
		SetBinding: func(_ context.Context, id string, revision int64, b assistantwire.ModelBinding) error {
			w.mu.Lock()
			defer w.mu.Unlock()
			if w.revisions[id] != revision {
				return errors.New("conflict")
			}
			w.bindings[id], w.revisions[id] = b, revision+1
			return nil
		},
		Resolved: func(_ context.Context, id string) (assistantwire.ModelBinding, error) {
			w.mu.Lock()
			defer w.mu.Unlock()
			if b := w.bindings[purposeMain]; b.Provider != "" {
				return b, nil
			}
			return w.bindings[purposeDefault], nil
		},
		Machine: func(context.Context) string {
			w.mu.Lock()
			defer w.mu.Unlock()
			return w.machine
		},
		SetMachine:  func(_ context.Context, id string) error { w.mu.Lock(); w.machine = id; w.mu.Unlock(); return nil },
		MachineName: func(id string) string { return "Computer " + id },
		Notice: func(_ context.Context, text string) error {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.notices = append(w.notices, text)
			return nil
		},
		Online: func(_ context.Context, id string) bool {
			w.mu.Lock()
			defer w.mu.Unlock()
			return !w.offline[id]
		},
		Fits: func(_ context.Context, machine, launcher string) (bool, error) {
			w.mu.Lock()
			defer w.mu.Unlock()
			for _, l := range w.has[machine] {
				if l == launcher {
					return false, nil
				}
			}
			return true, nil
		},
		Probe: func(_ context.Context, machine, launcher, model string) (bool, string, string) {
			w.mu.Lock()
			defer w.mu.Unlock()
			w.probes = append(w.probes, machine+"/"+launcher+"/"+model)
			if st, bad := w.failing[machine+"/"+launcher]; bad {
				return false, st, "API Error: " + st + " the key was refused"
			}
			return true, "ok", ""
		},
	})
}

// launcherSave is assistant.launcher's save: the default purpose's provider, with the launcher's own model.
func (w *world) launcherSave(name string) (func(context.Context) error, *int) {
	calls := new(int)
	return func(context.Context) error {
		w.mu.Lock()
		defer w.mu.Unlock()
		*calls++
		w.bindings[purposeDefault] = assistantwire.ModelBinding{Provider: "launcher." + name}
		w.revisions[purposeDefault]++
		return nil
	}, calls
}

// succeed is a main turn that began now and completed.
func succeed(w *world, d *Domain) {
	ctx := context.Background()
	w.tick()
	d.TurnStarted(ctx, true)
	w.tick()
	d.TurnEnded(ctx, true, "", false)
}

func status(t *testing.T, d *Domain) assistantwire.Recovery {
	t.Helper()
	st, err := d.Status(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func TestChangeRefusesABrokenLauncherAndSavesNothing(t *testing.T) {
	t.Parallel()
	w := newWorld()
	d := w.domain()
	save, calls := w.launcherSave("broken")
	err := d.Change(context.Background(), "assistant.launcher", Target{Launcher: "broken"}, save)
	if err == nil || !strings.Contains(err.Error(), "Not saved: assistant.launcher") || !strings.Contains(err.Error(), "(401)") ||
		!strings.Contains(err.Error(), "the key was refused") {
		t.Fatalf("broken launcher: %v", err)
	}
	if *calls != 0 || w.bindings[purposeDefault].Provider != "launcher.claude" {
		t.Fatalf("a refused change saved: calls=%d bindings=%+v", *calls, w.bindings)
	}
	if st := status(t, d); st.Probation != nil || st.Current.Launcher != "claude" {
		t.Fatalf("a refused change is on probation: %+v", st)
	}
	if len(w.probes) != 1 || w.probes[0] != "box/broken/" {
		t.Fatalf("probes %v: want the new launcher's default model on the assistant's computer", w.probes)
	}
}

func TestChangeSavesAPassingLauncherOnProbation(t *testing.T) {
	t.Parallel()
	w := newWorld()
	d := w.domain()
	succeed(w, d) // claude · good-model is known good
	since := w.tick()
	save, calls := w.launcherSave("fast")
	if err := d.Change(context.Background(), "assistant.launcher", Target{Launcher: "fast"}, save); err != nil {
		t.Fatal(err)
	}
	st := status(t, d)
	if *calls != 1 || st.Current.Launcher != "fast" || st.Probation == nil || st.Probation.Key != "assistant.launcher" ||
		!st.Probation.Since.Equal(since) || st.LastKnownGood == nil || st.LastKnownGood.Launcher != "claude" || !st.CanRevert {
		t.Fatalf("after a passing change: calls=%d status=%+v", *calls, st)
	}
	// A change that leaves the main conversation's setup as it is has nothing to prove.
	if err := d.Keep(context.Background(), "assistant.launcher", func(context.Context) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if st := status(t, d); st.Probation == nil || !st.Probation.Since.Equal(since) {
		t.Fatalf("a no-op change replaced the probation: %+v", st.Probation)
	}
}

func TestMachineSwitchNeedsTheTargetOnlineWithTheLauncherPassingThere(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, machine, want string
		offline, failing    bool
	}{
		{name: "offline", machine: "spare", offline: true, want: "Computer spare is offline"},
		{name: "without the launcher", machine: "bare", want: "Launcher claude is not on computer bare"},
		{name: "check fails there", machine: "spare", failing: true, want: "on computer spare failed (403)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			w := newWorld()
			w.offline[tc.machine] = tc.offline
			if tc.failing {
				w.failing[tc.machine+"/claude"] = "403"
			}
			d := w.domain()
			saved := false
			err := d.Change(context.Background(), "assistant.machine", Target{MachineID: tc.machine}, func(context.Context) error {
				saved = true
				return nil
			})
			if err == nil || !strings.Contains(err.Error(), tc.want) || saved || w.machine != "box" {
				t.Fatalf("switch to %s: err=%v saved=%v machine=%s", tc.machine, err, saved, w.machine)
			}
		})
	}
	w := newWorld()
	d := w.domain()
	err := d.Change(context.Background(), "assistant.machine", Target{MachineID: "spare"}, func(ctx context.Context) error {
		w.machine = "spare"
		return nil
	})
	if err != nil || w.machine != "spare" || len(w.probes) != 1 || w.probes[0] != "spare/claude/good-model" {
		t.Fatalf("a good switch: err=%v machine=%s probes=%v (want the main model checked on the target)", err, w.machine, w.probes)
	}
	if st := status(t, d); st.Probation == nil || st.Probation.Key != "assistant.machine" {
		t.Fatalf("switch not on probation: %+v", st)
	}
}

func TestLastKnownGoodComesOnlyFromASuccessfulMainTurn(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newWorld()
	d := w.domain()
	save, _ := w.launcherSave("fast")
	if err := d.Change(ctx, "assistant.launcher", Target{Launcher: "fast"}, save); err != nil {
		t.Fatal(err)
	}
	if st := status(t, d); st.LastKnownGood != nil || st.CanRevert {
		t.Fatalf("a saved setting made a last known good setup: %+v", st)
	}
	d.TurnStarted(ctx, false)
	d.TurnEnded(ctx, false, "", false) // another conversation's turn
	w.tick()
	d.TurnStarted(ctx, true)
	d.TurnEnded(ctx, true, proto.TurnErrorRateLimited, true)
	if st := status(t, d); st.LastKnownGood != nil {
		t.Fatalf("a failed or foreign turn made a last known good setup: %+v", st)
	}
	succeed(w, d)
	st := status(t, d)
	if st.LastKnownGood == nil || st.LastKnownGood.Launcher != "fast" || !st.LastKnownGood.At.Equal(w.now) || st.Probation != nil || st.CanRevert {
		t.Fatalf("after a successful main turn: %+v", st)
	}
	// It is kept: a manager that starts again reads it.
	if again := status(t, w.domain()); again.LastKnownGood == nil || again.LastKnownGood.Launcher != "fast" {
		t.Fatalf("last known good not kept: %+v", again)
	}
}

func TestProbationRollsBackOnTheNextFailedMainTurn(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct{ code, reason string }{
		{proto.TurnErrorNotLoggedIn, "the Claude Code CLI isn't signed in"},
		{proto.TurnErrorAuthFailed, "the model's key doesn't work"},
		{proto.TurnErrorModelRoute, "the model isn't available"},
	} {
		t.Run(tc.code, func(t *testing.T) {
			t.Parallel()
			ctx := context.Background()
			w := newWorld()
			d := w.domain()
			succeed(w, d)
			// The turn that makes the change began on the old setup: its end proves nothing of the new one.
			w.tick()
			d.TurnStarted(ctx, true)
			w.tick()
			save, _ := w.launcherSave("fast")
			if err := d.Change(ctx, "assistant.launcher", Target{Launcher: "fast"}, save); err != nil {
				t.Fatal(err)
			}
			w.tick()
			d.TurnEnded(ctx, true, "", false)
			if st := status(t, d); st.Probation == nil || st.LastKnownGood.Launcher != "claude" {
				t.Fatalf("the changing turn settled the probation: %+v", st)
			}
			// A failure that says nothing of the setup keeps it on probation.
			w.tick()
			d.TurnStarted(ctx, true)
			d.TurnEnded(ctx, true, proto.TurnErrorRateLimited, true)
			if st := status(t, d); st.Probation == nil || st.Current.Launcher != "fast" {
				t.Fatalf("a rate limit rolled back: %+v", st)
			}
			w.tick()
			d.TurnStarted(ctx, true)
			d.TurnEnded(ctx, true, tc.code, true)
			st := status(t, d)
			if st.Probation != nil || st.Current.Launcher != "claude" || st.Current.Model != "good-model" || st.Current.Effort != "high" || st.CanRevert {
				t.Fatalf("not rolled back after %s: %+v", tc.code, st)
			}
			if b := w.bindings[purposeDefault]; b != (assistantwire.ModelBinding{Provider: "launcher.claude", Model: "good-model", Effort: "high"}) {
				t.Fatalf("binding after rollback: %+v", b)
			}
			if len(w.notices) != 1 || !strings.Contains(w.notices[0], tc.reason) ||
				!strings.Contains(w.notices[0], "claude · good-model · Computer box") {
				t.Fatalf("notice %q", w.notices)
			}
		})
	}
}

func TestARefusedStartRollsBackTheSetupOnProbation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newWorld()
	d := w.domain()
	succeed(w, d)
	save, _ := w.launcherSave("fast")
	if err := d.Change(ctx, "assistant.launcher", Target{Launcher: "fast"}, save); err != nil {
		t.Fatal(err)
	}
	d.StartRefused(ctx, "box", "other", &rpc.Error{Code: proto.CodeLauncherMissing}) // another launcher: not the change's
	d.StartRefused(ctx, "box", "fast", &rpc.Error{Code: "node_busy"})
	if st := status(t, d); st.Probation == nil {
		t.Fatalf("an unrelated refusal rolled back: %+v", st)
	}
	d.StartRefused(ctx, "box", "fast", &rpc.Error{Code: proto.CodeLauncherMissing})
	if st := status(t, d); st.Probation != nil || st.Current.Launcher != "claude" || len(w.notices) != 1 ||
		!strings.Contains(w.notices[0], "the model entry isn't on that computer") {
		t.Fatalf("a refused start did not roll back: %+v %q", st, w.notices)
	}
}

func TestASuccessfulTurnEndsTheProbation(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newWorld()
	d := w.domain()
	succeed(w, d)
	save, _ := w.launcherSave("fast")
	if err := d.Change(ctx, "assistant.launcher", Target{Launcher: "fast"}, save); err != nil {
		t.Fatal(err)
	}
	succeed(w, d)
	st := status(t, d)
	if st.Probation != nil || st.LastKnownGood == nil || st.LastKnownGood.Launcher != "fast" || st.CanRevert || len(w.notices) != 0 {
		t.Fatalf("after the change's first good turn: %+v %q", st, w.notices)
	}
	// A failure now has no change to roll back.
	w.tick()
	d.TurnStarted(ctx, true)
	d.TurnEnded(ctx, true, proto.TurnErrorAuthFailed, true)
	if st := status(t, d); st.Current.Launcher != "fast" || len(w.notices) != 0 {
		t.Fatalf("a failure without probation changed the setup: %+v", st)
	}
}

func TestATurnOnASetupChangedMidwayProvesNothing(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newWorld()
	d := w.domain()
	w.tick()
	d.TurnStarted(ctx, true)
	w.bindings[purposeMain] = assistantwire.ModelBinding{Provider: "launcher.fast"} // changed outside the guard
	d.TurnEnded(ctx, true, "", false)
	if st := status(t, d); st.LastKnownGood != nil {
		t.Fatalf("a turn that began on another setup made it known good: %+v", st)
	}
}

func TestRevertGoesBackToTheLastKnownGoodSetup(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newWorld()
	d := w.domain()
	if _, err := d.Revert(ctx); !errors.Is(err, ErrNothingToRevert) {
		t.Fatalf("revert without a known good setup: %v", err)
	}
	succeed(w, d)
	if _, err := d.Revert(ctx); !errors.Is(err, ErrNothingToRevert) {
		t.Fatalf("revert to the setup in effect: %v", err)
	}
	w.bindings[purposeMain] = assistantwire.ModelBinding{Provider: "launcher.fast", Model: "fast-model"}
	w.machine = "spare"
	st, err := d.Revert(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := assistantwire.MainSetup{Launcher: "claude", Model: "good-model", Effort: "high", MachineID: "box"}
	if st.Current != want || st.CanRevert || w.bindings[purposeMain] != (assistantwire.ModelBinding{}) || w.machine != "box" {
		t.Fatalf("after revert: %+v bindings=%+v machine=%s", st, w.bindings, w.machine)
	}
}

func TestStepActionsOfferTheWayBack(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newWorld()
	d := w.domain()
	succeed(w, d)
	if action, alts := d.StepActions(ctx, proto.TurnErrorAuthFailed); action != "edit_provider" || strings.Join(alts, ",") != "test_assistant" {
		t.Fatalf("with nothing to go back to: %s %v", action, alts)
	}
	w.bindings[purposeMain] = assistantwire.ModelBinding{Provider: "launcher.fast"}
	for code, want := range map[string]string{
		proto.TurnErrorAuthFailed:  "test_assistant," + RevertAction,
		proto.TurnErrorNotLoggedIn: "login_claude," + RevertAction,
		proto.TurnErrorModelRoute:  "test_assistant," + RevertAction,
		proto.TurnErrorRateLimited: "",
	} {
		if _, alts := d.StepActions(ctx, code); strings.Join(alts, ",") != want {
			t.Errorf("%s: alternatives %v, want %s", code, alts, want)
		}
	}
}

func TestPersonaSettingsTextAndRestore(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	w := newWorld()
	d := w.domain()
	text, err := d.Text(ctx)
	if err != nil || !strings.Contains(text, "Now: launcher claude, model good-model, effort high, computer box") ||
		!strings.Contains(text, "Last known good: none yet") || !strings.Contains(text, "Nothing to restore") {
		t.Fatalf("get: %v %s", err, text)
	}
	if _, err := d.Restore(ctx); err == nil || !strings.Contains(err.Error(), "Nothing to restore") {
		t.Fatalf("restore with nothing to restore: %v", err)
	}
	succeed(w, d)
	save, _ := w.launcherSave("fast")
	if err := d.Change(ctx, "assistant.launcher", Target{Launcher: "fast"}, save); err != nil {
		t.Fatal(err)
	}
	text, _ = d.Text(ctx)
	if !strings.Contains(text, "Probation: assistant.launcher since 2026-03-04T05:") || !strings.Contains(text, "action restore goes back") {
		t.Fatalf("get on probation: %s", text)
	}
	out, err := d.Restore(ctx)
	if err != nil || !strings.HasPrefix(out, "Restored the last known good setup") || !strings.Contains(out, "Now: launcher claude") ||
		!strings.Contains(out, "Probation: none") {
		t.Fatalf("restore: %v %s", err, out)
	}
}

func TestLauncherPickAndText(t *testing.T) {
	t.Parallel()
	ls := []proto.Launcher{{Name: "claude", Model: "m"}, {Name: "fast"}}
	if got := LauncherText("claude", ls, nil); got != "now: claude\navailable:\n- claude (model m)\n- fast (model none)\n" {
		t.Fatalf("text %q", got)
	}
	if got := LauncherText("claude", nil, errors.New("offline")); got != "now: claude (the machine's launchers could not be listed: offline)" {
		t.Fatalf("text %q", got)
	}
	for raw, want := range map[string]string{`"fast"`: "fast", `" claude "`: "", `"nowhere"`: "error", `""`: "error", `3`: "error"} {
		name, err := PickLauncher(json.RawMessage(raw), "claude", ls, nil)
		if got := map[bool]string{true: "error", false: name}[err != nil]; got != want {
			t.Errorf("%s: %q %v, want %q", raw, name, err, want)
		}
	}
}
