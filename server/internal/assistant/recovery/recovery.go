// Package recovery keeps the main conversation from locking itself out by changing what it runs on. A change of its
// launcher, model or computer is checked live before it is saved (Change), and stays on probation until the main
// conversation's next turn: a success keeps it, a failure that the setup can cause (signed out, a refused key, a model
// the service does not route, a launcher missing) puts back the last setup a main turn completed with, and says so in
// the main conversation. The owner can go back to that setup outside the chat too (Register's routes, Revert).
package recovery

import (
	"cmp"
	"context"
	"errors"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// The settings it keeps in the manager's settings table, and persona_settings' key for it.
const (
	GoodKey      = "assistant.lkg"                // the last known good setup
	ProbationKey = "assistant.recovery.probation" // the change the next main turn tests
	SettingKey   = "assistant.recovery"           // get, and restore to the last known good setup
)

// What describe says of the settings that can stop the main conversation.
const (
	Applies           = "from the main conversation's next turn, which keeps it or rolls it back"
	AppliesRestore    = "at once: the main conversation's next turn runs on the restored setup"
	PreflightLauncher = "the launcher's one-word check on the assistant's computer; nothing is saved when it fails"
	PreflightMachine  = "the computer is online and has the main conversation's launcher, whose one-word check passes there; nothing is saved when it fails"
)

// The model purposes whose saved bindings make up the main conversation's setup: the default of Persona's
// conversations, and the main conversation's own.
const (
	purposeDefault = "assistant"
	purposeMain    = "assistant.main"
)

// ErrNothingToRevert: no last known good setup is kept, or it is the one in effect.
var ErrNothingToRevert = i18n.Err("assistant-recovery.nothing_to_revert")

type Store interface {
	Setting(ctx context.Context, key string, v any) (bool, error)
	PutSetting(ctx context.Context, key string, v any) error
}

type Dependencies struct {
	Store    func() Store
	Now      func() time.Time
	Logf     func(string, ...any)
	Language func(context.Context) i18n.Lang

	// Binding is purpose's saved model binding (zero when none is saved) and its record's revision; SetBinding saves
	// one over that revision. Resolved is the binding purpose's conversations run with.
	Binding    func(ctx context.Context, purpose string) (assistantwire.ModelBinding, int64, error)
	SetBinding func(ctx context.Context, purpose string, revision int64, b assistantwire.ModelBinding) error
	Resolved   func(ctx context.Context, purpose string) (assistantwire.ModelBinding, error)
	// Machine is the computer the assistant's conversations start on (assistant.machine); SetMachine saves it.
	Machine    func(ctx context.Context) string
	SetMachine func(ctx context.Context, machine string) error
	// MachineName is a computer's name for the owner; Notice writes a line for the owner into the main conversation.
	MachineName func(machine string) string
	Notice      func(ctx context.Context, text string) error

	// Online: machine's node can be called now. Fits: launcher can run the main conversation on machine; gone, it is
	// not there; refused, why it cannot. Probe is launcher's one-word check of model ("" its default) on machine,
	// within ProbeTimeout: ok, else the check's status and error.
	Online       func(ctx context.Context, machine string) bool
	Fits         func(ctx context.Context, machine, launcher string) (gone bool, refused error)
	Probe        func(ctx context.Context, machine, launcher, model string) (ok bool, status, detail string)
	ProbeTimeout time.Duration
}

// setup is what the main conversation runs on, with the saved bindings that a rollback writes back.
type setup struct {
	assistantwire.MainSetup
	Bindings map[string]assistantwire.ModelBinding `json:"bindings,omitempty"`
}

// goodSetup is a setup a main turn completed with, and when (GoodKey).
type goodSetup struct {
	setup
	At time.Time `json:"at"`
}

// probation is a change the next main turn tests (ProbationKey): Before is what a failure goes back to, the last known
// good setup when there was one, else the setup the change replaced.
type probation struct {
	Key    string    `json:"key"`
	Since  time.Time `json:"since"`
	Before goodSetup `json:"before"`
}

// started is the main conversation's turn under way: when it began and the setup it began on.
type started struct {
	at time.Time
	on assistantwire.MainSetup
}

type Domain struct {
	deps Dependencies
	now  func() time.Time
	logf func(string, ...any)

	change sync.Mutex // one change of the setup, its probation or the last known good setup at a time

	mu     sync.Mutex
	loaded bool
	good   *goodSetup
	trial  *probation
	turn   *started
}

func New(deps Dependencies) *Domain {
	d := &Domain{deps: deps, now: deps.Now, logf: deps.Logf}
	if d.now == nil {
		d.now = time.Now
	}
	if d.logf == nil {
		d.logf = func(string, ...any) {}
	}
	return d
}

func (d *Domain) store() Store {
	if d.deps.Store == nil {
		return nil
	}
	return d.deps.Store()
}

func (d *Domain) lang(ctx context.Context) i18n.Lang {
	if d.deps.Language == nil {
		return i18n.Default
	}
	return d.deps.Language(ctx)
}

// current is the setup in effect. A binding that does not resolve (its provider gone) is read as saved, the main
// conversation's own record over the default's.
func (d *Domain) current(ctx context.Context) (setup, error) {
	s := setup{Bindings: map[string]assistantwire.ModelBinding{}}
	for _, id := range []string{purposeDefault, purposeMain} {
		b, _, err := d.deps.Binding(ctx, id)
		if err != nil {
			return setup{}, err
		}
		s.Bindings[id] = b
	}
	b, err := d.deps.Resolved(ctx, purposeMain)
	if err != nil {
		if b = s.Bindings[purposeMain]; b.Provider == "" {
			b = s.Bindings[purposeDefault]
		}
	}
	s.MainSetup = assistantwire.MainSetup{Launcher: strings.TrimPrefix(b.Provider, "launcher."), Model: b.Model, Effort: b.Effort,
		MachineID: d.deps.Machine(ctx)}
	return s, nil
}

// state is the last known good setup and the probation, read once from the store.
func (d *Domain) state(ctx context.Context) (*goodSetup, *probation, error) {
	d.mu.Lock()
	if d.loaded {
		defer d.mu.Unlock()
		return d.good, d.trial, nil
	}
	d.mu.Unlock()
	var g goodSetup
	var p probation
	if st := d.store(); st != nil {
		if _, err := st.Setting(ctx, GoodKey, &g); err != nil {
			return nil, nil, err
		}
		if _, err := st.Setting(ctx, ProbationKey, &p); err != nil {
			return nil, nil, err
		}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.loaded {
		d.loaded = true
		if !g.At.IsZero() {
			d.good = &g
		}
		if p.Key != "" {
			d.trial = &p
		}
	}
	return d.good, d.trial, nil
}

func (d *Domain) put(ctx context.Context, key string, v any) error {
	if st := d.store(); st != nil {
		return st.PutSetting(ctx, key, v)
	}
	return nil
}

// keepGood saves g as the last known good setup; callers hold change.
func (d *Domain) keepGood(ctx context.Context, g *goodSetup) {
	if err := d.put(ctx, GoodKey, g); err != nil {
		d.logf("assistant: recovery: last known good: %v", err)
		return
	}
	d.mu.Lock()
	d.good = g
	d.mu.Unlock()
}

// setTrial saves p as the probation (nil: none); callers hold change.
func (d *Domain) setTrial(ctx context.Context, p *probation) error {
	if err := d.put(ctx, ProbationKey, p); err != nil {
		return err
	}
	d.mu.Lock()
	d.trial = p
	d.mu.Unlock()
	return nil
}

// Target is a setup a change asks for: "" keeps what the main conversation runs on now.
type Target struct {
	Launcher  string
	Model     string // "": the launcher's default when Launcher changes it, else the model in effect
	MachineID string
}

// Change saves a change of what the main conversation runs on, with key the setting it changes. save runs only once
// next passed its live check: its computer is online and can run its launcher, and the launcher's one-word check of
// its model passes there. A refusal is an error that says what failed, and nothing is saved. The change is then on
// probation (Keep). Every setting that can stop the main conversation saves through it.
func (d *Domain) Change(ctx context.Context, key string, next Target, save func(context.Context) error) error {
	cur, err := d.current(ctx)
	if err != nil {
		return err
	}
	if err := d.check(ctx, key, cur.MainSetup, next); err != nil {
		return err
	}
	return d.Keep(ctx, key, save)
}

func (d *Domain) check(ctx context.Context, key string, cur assistantwire.MainSetup, next Target) error {
	t := assistantwire.MainSetup{Launcher: cmp.Or(next.Launcher, cur.Launcher), Model: next.Model, MachineID: cmp.Or(next.MachineID, cur.MachineID)}
	if t.Model == "" && t.Launcher == cur.Launcher {
		t.Model = cur.Model
	}
	if t.MachineID == "" || t.Launcher == "" {
		return nil // no computer or launcher yet: the main conversation does not run, nothing to check it on
	}
	refused := prompts.RecoveryRefused{Key: key, Machine: t.MachineID, Launcher: t.Launcher, Model: t.Model}
	if !d.deps.Online(ctx, t.MachineID) {
		refused.Offline = true
		return errors.New(prompts.RenderRecoveryRefused(refused))
	}
	if t.MachineID != cur.MachineID || t.Launcher != cur.Launcher {
		gone, err := d.deps.Fits(ctx, t.MachineID, t.Launcher)
		if gone || err != nil {
			refused.Gone = gone
			if err != nil {
				refused.Unfit = i18n.Localize(err, i18n.En)
			}
			return errors.New(prompts.RenderRecoveryRefused(refused))
		}
	}
	pctx := ctx
	if d.deps.ProbeTimeout > 0 {
		var cancel context.CancelFunc
		pctx, cancel = context.WithTimeout(ctx, d.deps.ProbeTimeout)
		defer cancel()
	}
	if ok, status, detail := d.deps.Probe(pctx, t.MachineID, t.Launcher, t.Model); !ok {
		refused.Status, refused.Error = cmp.Or(status, "failed"), detail
		return errors.New(prompts.RenderRecoveryRefused(refused))
	}
	return nil
}

// Keep saves with save a change of what the main conversation runs on that its caller checked, and puts it on
// probation when it changed the setup in effect: the main conversation's next turn keeps it, or rolls it back when it
// fails for what it runs on. A change on top of one still on probation goes back as far as that one does.
func (d *Domain) Keep(ctx context.Context, key string, save func(context.Context) error) error {
	d.change.Lock()
	defer d.change.Unlock()
	before, err := d.current(ctx)
	if err != nil {
		return err
	}
	good, trial, err := d.state(ctx)
	if err != nil {
		return err
	}
	if err := save(ctx); err != nil {
		return err
	}
	after, err := d.current(ctx)
	if err != nil {
		d.logf("assistant: recovery: %s saved, its probation not kept: %v", key, err)
		return nil
	}
	if after.MainSetup == before.MainSetup {
		return nil
	}
	back := goodSetup{setup: before}
	switch {
	case trial != nil:
		back = trial.Before
	case good != nil:
		back = *good
	}
	if err := d.setTrial(ctx, &probation{Key: key, Since: d.now().UTC(), Before: back}); err != nil {
		d.logf("assistant: recovery: %s saved, its probation not kept: %v", key, err)
	}
	return nil
}

// TurnStarted: the main conversation began a new turn (main false: another conversation's, or one seen before). It
// runs on the setup in effect now; the first sight of a turn counts (the hub's event and the machine's list both
// report it).
func (d *Domain) TurnStarted(ctx context.Context, main bool) {
	if !main {
		return
	}
	d.mu.Lock()
	seen := d.turn != nil
	d.mu.Unlock()
	if seen {
		return
	}
	on, err := d.current(ctx)
	if err != nil {
		return
	}
	d.mu.Lock()
	if d.turn == nil {
		d.turn = &started{at: d.now(), on: on.MainSetup}
	}
	d.mu.Unlock()
}

// TurnEnded: a turn of the main conversation ended (main false: another conversation's), failed with code ("" when it
// does not say) or not. A success keeps the setup in effect as the last known good one and ends the probation it
// tested; a failure for what the setup runs on (locksOut) rolls the probation it tested back. A turn that began before
// the change on probation, or on another setup than the one in effect now, tests nothing.
func (d *Domain) TurnEnded(ctx context.Context, main bool, code string, failed bool) {
	if !main {
		return
	}
	d.mu.Lock()
	began := d.turn
	d.turn = nil
	d.mu.Unlock()
	d.change.Lock()
	defer d.change.Unlock()
	cur, err := d.current(ctx)
	if err != nil {
		d.logf("assistant: recovery: main turn: %v", err)
		return
	}
	if began != nil && began.on != cur.MainSetup {
		return
	}
	_, trial, err := d.state(ctx)
	if err != nil {
		d.logf("assistant: recovery: main turn: %v", err)
		return
	}
	if trial != nil && began != nil && began.at.Before(trial.Since) {
		return
	}
	switch {
	case !failed:
		d.keepGood(ctx, &goodSetup{setup: cur, At: d.now().UTC()})
		if trial != nil {
			if err := d.setTrial(ctx, nil); err != nil {
				d.logf("assistant: recovery: end probation of %s: %v", trial.Key, err)
			}
		}
	case trial != nil && locksOut(code):
		d.rollback(ctx, *trial, code)
	}
}

// StartRefused: a start of an assistant conversation on machine with launcher was refused (nil: it went). A refusal
// that says Claude Code or the launcher is missing there, on the setup on probation, rolls that back.
func (d *Domain) StartRefused(ctx context.Context, machine, launcher string, refusal *rpc.Error) {
	if refusal == nil || !locksOut(refusal.Code) {
		return
	}
	code := refusal.Code
	d.change.Lock()
	defer d.change.Unlock()
	_, trial, err := d.state(ctx)
	if err != nil || trial == nil {
		return
	}
	if cur, err := d.current(ctx); err == nil && cur.MachineID == machine && cur.Launcher == launcher {
		d.rollback(ctx, *trial, code)
	}
}

// rollback puts p's setup back, ends p and tells the owner in the main conversation why; callers hold change.
func (d *Domain) rollback(ctx context.Context, p probation, code string) {
	if err := d.restore(ctx, p.Before.setup); err != nil {
		d.logf("assistant: recovery: roll %s back: %v", p.Key, err)
		return
	}
	if err := d.setTrial(ctx, nil); err != nil {
		d.logf("assistant: recovery: end probation of %s: %v", p.Key, err)
	}
	d.logf("assistant: recovery: %s rolled back after %s", p.Key, code)
	if d.deps.Notice == nil {
		return
	}
	l := d.lang(ctx)
	text := i18n.T(l, "assistant-recovery.rolled_back", i18n.Args{"reason": i18n.T(l, "assistant-recovery.reason_"+code), "setup": d.named(p.Before.MainSetup)})
	if err := d.deps.Notice(ctx, text); err != nil {
		d.logf("assistant: recovery: notice: %v", err)
	}
}

// named is a setup as the owner reads it: its launcher, model and computer, by name.
func (d *Domain) named(s assistantwire.MainSetup) string {
	machine := s.MachineID
	if machine != "" && d.deps.MachineName != nil {
		machine = d.deps.MachineName(machine)
	}
	var parts []string
	for _, p := range []string{s.Launcher, s.Model, machine} {
		if p != "" {
			parts = append(parts, p)
		}
	}
	return strings.Join(parts, " · ")
}

// restore saves to's bindings and computer where they differ from what is saved.
func (d *Domain) restore(ctx context.Context, to setup) error {
	for _, id := range []string{purposeDefault, purposeMain} {
		want, ok := to.Bindings[id]
		if !ok {
			continue
		}
		saved, revision, err := d.deps.Binding(ctx, id)
		if err != nil {
			return err
		}
		if !saved.Equal(want) {
			if err := d.deps.SetBinding(ctx, id, revision, want); err != nil {
				return err
			}
		}
	}
	if to.MachineID != "" && to.MachineID != d.deps.Machine(ctx) {
		return d.deps.SetMachine(ctx, to.MachineID)
	}
	return nil
}

// Status is the recovery as GET /api/v1/assistant/recovery answers it.
func (d *Domain) Status(ctx context.Context) (assistantwire.Recovery, error) {
	cur, err := d.current(ctx)
	if err != nil {
		return assistantwire.Recovery{}, err
	}
	good, trial, err := d.state(ctx)
	if err != nil {
		return assistantwire.Recovery{}, err
	}
	out := assistantwire.Recovery{Current: cur.MainSetup}
	if good != nil {
		out.LastKnownGood = &assistantwire.MainGoodSetup{MainSetup: good.MainSetup, At: good.At.UTC().Truncate(time.Second)}
		out.CanRevert = good.MainSetup != cur.MainSetup
	}
	if trial != nil {
		out.Probation = &assistantwire.MainProbation{Key: trial.Key, Since: trial.Since.UTC().Truncate(time.Second)}
	}
	return out, nil
}

// Revert puts the last known good setup back and ends the probation; ErrNothingToRevert when there is none, or it is
// the one in effect.
func (d *Domain) Revert(ctx context.Context) (assistantwire.Recovery, error) {
	if err := d.revert(ctx); err != nil {
		return assistantwire.Recovery{}, err
	}
	return d.Status(ctx)
}

func (d *Domain) revert(ctx context.Context) error {
	d.change.Lock()
	defer d.change.Unlock()
	cur, err := d.current(ctx)
	if err != nil {
		return err
	}
	good, trial, err := d.state(ctx)
	if err != nil {
		return err
	}
	if good == nil || good.MainSetup == cur.MainSetup {
		return ErrNothingToRevert
	}
	if err := d.restore(ctx, good.setup); err != nil {
		return err
	}
	if trial != nil {
		return d.setTrial(ctx, nil)
	}
	return nil
}

// StepActions is the setup card's action for the main conversation's model step that failed with code, and its
// alternatives: going back to the last known good setup is one when the failure can come from the setup (signed out,
// a refused key, a model the service does not route) and that setup differs from the one in effect.
func (d *Domain) StepActions(ctx context.Context, code string) (string, []string) {
	action, alts := stepActions(code)
	if locksOut(code) {
		if st, err := d.Status(ctx); err == nil && st.CanRevert {
			alts = append(alts, RevertAction)
		}
	}
	return action, alts
}
