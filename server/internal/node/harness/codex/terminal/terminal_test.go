package terminal

import (
	"context"
	"errors"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/screen"
)

type stepClock struct{ now time.Time }

func (c *stepClock) Now() time.Time        { return c.now }
func (c *stepClock) Sleep(d time.Duration) { c.now = c.now.Add(d) }
func (c *stepClock) After(d time.Duration) <-chan time.Time {
	c.Sleep(d)
	tick := make(chan time.Time, 1)
	tick <- c.now
	return tick
}
func (c *stepClock) WithTimeout(ctx context.Context, _ time.Duration) (context.Context, context.CancelFunc) {
	return context.WithCancel(ctx)
}

type scriptedPane struct {
	screens []screen.CodexScreen
	keys    []string
	pastes  []string
}

func (p *scriptedPane) Screen(context.Context, string) (screen.CodexScreen, error) {
	if len(p.screens) == 0 {
		return screen.CodexScreen{}, errors.New("an extra screen read")
	}
	current := p.screens[0]
	p.screens = p.screens[1:]
	return current, nil
}

func (p *scriptedPane) Keys(_ context.Context, _ string, keys ...string) error {
	p.keys = append(p.keys, keys...)
	return nil
}

func (p *scriptedPane) Text(_ context.Context, _ string, text string) error {
	p.pastes = append(p.pastes, text)
	return nil
}

func testTerminal(p Pane) Terminal {
	return New(Options{
		Pane: p, Clock: &stepClock{}, Step: time.Millisecond, Poll: time.Millisecond, Confirm: time.Second,
		CleanText: func(text string) string { return text },
		Refuse:    func(code, _ string, _ map[string]any) error { return errors.New(code) },
		Uncertain: func(err error) error { return err },
	})
}

func TestSubmissionRequiresMatchingPasteAndEmptyComposer(t *testing.T) {
	t.Parallel()
	p := &scriptedPane{screens: []screen.CodexScreen{
		{View: screen.CodexTranscript}, {View: screen.CodexComposer},
		{View: screen.CodexComposer, Draft: "message"},
		{View: screen.CodexComposer, Draft: "message"}, {View: screen.CodexComposer},
	}}
	driver := testTerminal(p)
	ctx := t.Context()
	if err := driver.Ready(ctx, "pane", true); err != nil {
		t.Fatal(err)
	}
	if err := driver.Type(ctx, "pane", "message", func(draft string) bool { return draft == "message" }); err != nil {
		t.Fatal(err)
	}
	if err := driver.Submitted(ctx, "pane"); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(p.keys, []string{"q", "enter"}) ||
		!slices.Equal(p.pastes, []string{screen.PasteStart + "message" + screen.PasteEnd}) || len(p.screens) != 0 {
		t.Fatalf("keys=%v, pastes=%v, unread screens=%d", p.keys, p.pastes, len(p.screens))
	}
}

func TestApprovalRevisionMustMatchBeforeKeyboardInput(t *testing.T) {
	t.Parallel()
	expected := screen.CodexApprovalDialog{
		Rev: "old", Options: []screen.CodexOption{{Key: "1", Label: "Yes, proceed"}},
	}
	p := &scriptedPane{screens: []screen.CodexScreen{{View: screen.CodexApproval, Approval: &screen.CodexApprovalDialog{Rev: "new"}}}}
	err := testTerminal(p).Approve(t.Context(), "pane", &expected, proto.Resolution{Allow: proto.Bool(true)})
	if err == nil || err.Error() != screen.PromptChanged || len(p.keys) != 0 || len(p.pastes) != 0 {
		t.Fatalf("error=%v, keys=%v, pastes=%v", err, p.keys, p.pastes)
	}
}

type stopFixture struct {
	interrupted bool
	observed    int
}

func (f *stopFixture) Interrupt(context.Context) bool {
	f.interrupted = true
	return false
}

func (f *stopFixture) Observe(context.Context) (StopObservation, error) {
	f.observed++
	return StopObservation{Running: f.observed < 3, Codex: f.observed == 1}, nil
}

func TestStopNeverFollowsUpOnAReplacementAgent(t *testing.T) {
	t.Parallel()
	p := &scriptedPane{}
	session := &stopFixture{}
	stopped, err := testTerminal(p).Stop(t.Context(), "pane", proto.StatusWorking, 2*time.Second, session)
	if err != nil || !stopped || !session.interrupted || !slices.Equal(p.keys, []string{"ctrl+c", "ctrl+c"}) {
		t.Fatalf("stopped=%t, error=%v, interrupted=%t, keys=%v", stopped, err, session.interrupted, p.keys)
	}
}

type resumeFixture struct {
	t         *testing.T
	events    []string
	file      string
	startErr  error
	uncertain error
}

func (f *resumeFixture) Open(_ context.Context, _ Tab) (ResumePane, error) {
	f.events = append(f.events, "open")
	return f, nil
}

func (f *resumeFixture) Bind(pane, session string) {
	f.events = append(f.events, "bind:"+pane+":"+session)
}

func (f *resumeFixture) Observed(_ context.Context, session, pane string) bool {
	f.events = append(f.events, "observe:"+pane+":"+session)
	return true
}

func (*resumeFixture) ID() string { return "pane" }

func (f *resumeFixture) SettleShell(context.Context) error {
	f.events = append(f.events, "settle shell")
	return nil
}

func (f *resumeFixture) Run(_ context.Context, file string) (func(), error) {
	f.file = file
	f.events = append(f.events, "run")
	b, err := os.ReadFile(file)
	if err != nil || string(b) != "{}" {
		f.t.Fatalf("start file=%q, error=%v", b, err)
	}
	return func() { f.events = append(f.events, "clean run") }, f.startErr
}

func (f *resumeFixture) SettleStartup(context.Context) {
	f.events = append(f.events, "settle startup")
}
func (*resumeFixture) RecentOutput(context.Context) string { return "" }
func (f *resumeFixture) ReconcileStart(context.Context, string, error) error {
	f.events = append(f.events, "reconcile")
	return f.uncertain
}

func TestResumeBindsOnlyAfterHostAcceptsTheLaunch(t *testing.T) {
	t.Parallel()
	req := ResumeRequest{Tab: Tab{Session: "original"}, StateDir: t.TempDir(), StartFile: []byte("{}"), Timeout: time.Minute}
	f := &resumeFixture{t: t}
	err := Resume(t.Context(), req, f, &stepClock{})
	want := []string{"open", "run", "bind:pane:original", "observe:pane:original", "settle startup", "clean run"}
	if err != nil || !slices.Equal(f.events, want) {
		t.Fatalf("error=%v, events=%v, want %v", err, f.events, want)
	}
	if _, err := os.Stat(f.file); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("start file remains, stat error=%v", err)
	}
}

func TestResumeReconcilesAnAdoptedPaneWithAnUncertainPrompt(t *testing.T) {
	t.Parallel()
	req := ResumeRequest{Tab: Tab{Session: "original"}, StateDir: t.TempDir(), StartFile: []byte("{}"), InPane: true, HasPrompt: true, Timeout: time.Minute}
	f := &resumeFixture{t: t, startErr: errors.New("write lost"), uncertain: errors.New("prompt may have gone")}
	err := Resume(t.Context(), req, f, &stepClock{})
	want := []string{"open", "settle shell", "run", "reconcile"}
	if !errors.Is(err, f.uncertain) || !slices.Equal(f.events, want) {
		t.Fatalf("error=%v, events=%v, want %v", err, f.events, want)
	}
}

func TestSwitchCommandKeepsLauncherRestrictionsAndEffort(t *testing.T) {
	t.Parallel()
	conflict := errors.New("launcher pins its sandbox")
	command := SwitchCommand{
		ReadOnly: func(_ string, args []string, mode string) ([]string, error) {
			if mode == "plan" {
				return nil, conflict
			}
			return args, nil
		},
		InheritsEffort: func(args []string) bool { return slices.Equal(args, []string{"configured"}) },
		Bypass:         func(_ string, args []string) []string { return append(args, "bypass") },
		Execution: func(args []string, effort string) []string {
			if effort == "" {
				return args
			}
			return append(args, effort)
		},
	}
	if args, err := command.Args("work", []string{"configured"}, "plan", "high"); !errors.Is(err, conflict) || args != nil {
		t.Fatalf("read-only conflict returned %q, %v", args, err)
	}
	if args, err := command.Args("work", []string{"configured"}, proto.ModeBypass, "high"); err != nil || !slices.Equal(args, []string{"configured", "bypass"}) {
		t.Fatalf("inherited effort returned %q, %v", args, err)
	}
	if args, err := command.Args("work", []string{"plain"}, "", "high"); err != nil || !slices.Equal(args, []string{"plain", "high"}) {
		t.Fatalf("explicit effort returned %q, %v", args, err)
	}
}
