package models

import (
	"context"
	"maps"
	"slices"
	"sort"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/launcherdiag"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

// Launcher health records failed starts, observed quota limits, and explicit checks.
// Placement uses the latest applicable evidence.

const launchersHealthKey = "launchers.health"

// The launcher's states.
const (
	HealthOK        = "ok"
	HealthFailing   = "failing"
	HealthRepairing = "repairing" // stored by older managers
	HealthBlocked   = "blocked"   // requires a fix on the machine
)

// The classes of a launcher's error (ClassifyLauncherError).
const (
	// ErrKindOnboarding: Claude Code's first-run setup is unfinished (hasCompletedOnboarding is missing or false).
	// An explicit passing check can clear the record once setup is done.
	ErrKindOnboarding  = "onboarding"
	ErrKindModelRoute  = "model_route"
	ErrKindAuth        = "auth"
	ErrKindCLIOutdated = "cli_outdated"
	ErrKindTimeout     = "timeout"
	ErrKindOther       = "other"
	// ErrKindUsageLimit: the subscription's usage limit is used up (LauncherHealth.ResetsAt, when known). Unusable until
	// it resets or a newer successful check supersedes it.
	ErrKindUsageLimit = "usage_limit"
	// ErrKindUpstream: the gateway reported an exhausted upstream account pool (#13372).
	ErrKindUpstream = "upstream"
	// ErrKindNotInTerminal: a start's new terminal tab could not run the launcher, or its claude (node/shellmiss.go,
	// #1642): the terminal reads other startup files than the login shell the launchers are listed and checked in, so
	// a passing check does not clear the block. A terminal start that
	// that works clears it (or it goes stale).
	ErrKindNotInTerminal = "not_in_terminal"
)

const (
	// HealthStale: a failure older than this no longer keeps a launcher from being used (a usage limit with a known
	// reset, its own or one of its families': until the reset instead). An agent's turn counts from its own time.
	HealthStale          = 6 * time.Hour
	transientStartHealth = 5 * time.Minute
	// HealthLimitMax: a usage limit said to reset further ahead than this was misread (a weekly limit resets within 7
	// days): the record counts as one without a reset.
	HealthLimitMax = 8 * 24 * time.Hour
	// HealthCheckTimeout bounds one check (the node's own is 150 seconds).
	HealthCheckTimeout = 170 * time.Second
)

// LauncherHealth is one launcher on one machine as last checked.
type LauncherHealth struct {
	Machine   string    `json:"machine"`
	Launcher  string    `json:"launcher"`
	Agent     string    `json:"agent,omitempty"` // claude, codex… (as the check ran it)
	State     string    `json:"state"`
	Kind      string    `json:"kind,omitempty"` // the error's class; "" when it works
	Error     string    `json:"error,omitempty"`
	Model     string    `json:"model,omitempty"` // which model answered
	Millis    int       `json:"millis,omitempty"`
	CheckedAt time.Time `json:"checked_at"`
	Source    string    `json:"source"`          // check | start (an agent's start failed) | session (an agent's turn met a usage limit)
	Fails     int       `json:"fails,omitempty"` // failures in a row
	// MissingFails: of those, the latest ones in a row that found no claude command ("command not found: claude"); any
	// other outcome resets it. Readiness tells one such miss, which a Claude Code self-update can cause, from a removal.
	MissingFails int `json:"missing_fails,omitempty"`
	// Repairs are this run of failures' repair rounds; BlockedReason says why it was given up on.
	Repairs       int            `json:"repairs,omitempty"`
	Repair        *LauncherFixed `json:"repair,omitempty"`
	BlockedReason string         `json:"blocked_reason,omitempty"`
	// ResetsAt: Kind is ErrKindUsageLimit and this is when the limit resets (read off the check's words when they name a
	// time zone, or an agent's own record of the limit): the launcher counts as Unusable until then, and no longer after.
	// With LimitModels it is the latest of their resets, unknown while any of theirs is.
	ResetsAt *time.Time `json:"resets_at,omitempty"`
	// LimitModels: Kind is ErrKindUsageLimit and these model families' own limits are used up (opus, sonnet, haiku), or
	// these models' (their ids, on a gateway that counts a quota per model: UnusableFor); none: the limit names
	// neither, and any model's answer shows it is over (RecordHealth's merge rules).
	LimitModels []string `json:"limit_models,omitempty"`
	// LimitResets: when each of LimitModels resets, for those whose reset is known. Without it a known ResetsAt is every
	// family's reset (limitResets: records from before it).
	LimitResets map[string]time.Time `json:"limit_resets,omitempty"`
	// rev is the record's version in this hub (healthBook.rev): a probe's result is current only against the version
	// it read.
	rev uint64
}

// LauncherFixed is the latest repair of a launcher.
type LauncherFixed struct {
	Action    string    `json:"action"` // upgrade_cli | agent
	At        time.Time `json:"at"`
	OK        bool      `json:"ok"`
	Output    string    `json:"output,omitempty"`
	Machine   string    `json:"machine,omitempty"` // the repair agent's
	SessionID string    `json:"session_id,omitempty"`
	TodoID    string    `json:"todo_id,omitempty"`
}

// healthStore is what launchersHealthKey holds.
type healthStore struct {
	Records []LauncherHealth `json:"records"`
	// Counted are the app's failed starts already counted (launcher_health_starts.go), kept across a restart while the
	// node may still list them.
	Counted []countedStart `json:"counted_starts,omitempty"`
}

type healthBook struct {
	mu     sync.Mutex
	loaded bool
	recs   map[string]*LauncherHealth // by healthKey
	rev    uint64                     // the latest LauncherHealth.rev given
	// The app's starts answered at once (launcher_health_starts.go): those seen starting, by machine and session, and
	// the failed ones already counted, when (kept with the records: healthStore.Counted).
	starting map[[2]string]startWatch
	counted  map[[2]string]time.Time
}

func healthKey(machine, launcher string) string { return machine + "/" + launcher }

// ---- what is stored ----

// healthLoadLocked reads the records once (b.mu held).
func (s *Domain) healthLoadLocked(ctx context.Context) {
	b := &s.health
	if b.loaded {
		return
	}
	b.recs = map[string]*LauncherHealth{}
	var stored healthStore
	if st := s.store(); st != nil {
		// Bounded: b.mu is held, and every start waits for it (#5467).
		rctx, cancel := context.WithTimeout(ctx, s.historyTimeout)
		_, err := st.Setting(rctx, launchersHealthKey, &stored)
		cancel()
		if err != nil {
			s.logf("launcher health: read: %v", err)
			return // read again next time
		}
	}
	for i := range stored.Records {
		r := stored.Records[i]
		if r.State == HealthRepairing {
			r.State = HealthFailing
		}
		b.recs[healthKey(r.Machine, r.Launcher)] = &r
	}
	for _, c := range stored.Counted {
		if b.counted == nil {
			b.counted = map[[2]string]time.Time{}
		}
		if key := [2]string{c.Machine, c.Session}; b.counted[key].IsZero() {
			b.counted[key] = c.At
		}
	}
	b.loaded = true
}

// healthSaveLocked writes the records (b.mu held); no database keeps them in memory only.
func (s *Domain) healthSaveLocked(ctx context.Context) {
	st := s.store()
	b := &s.health
	if st == nil || !b.loaded {
		return // not over what could not be read
	}
	out := healthStore{Records: make([]LauncherHealth, 0, len(b.recs))}
	for _, r := range b.recs {
		out.Records = append(out.Records, *r)
	}
	sort.Slice(out.Records, func(i, j int) bool {
		return healthKey(out.Records[i].Machine, out.Records[i].Launcher) < healthKey(out.Records[j].Machine, out.Records[j].Launcher)
	})
	for key, at := range b.counted {
		if time.Since(at) <= startFollowFor {
			out.Counted = append(out.Counted, countedStart{Machine: key[0], Session: key[1], At: at})
		}
	}
	sort.Slice(out.Counted, func(i, j int) bool {
		return out.Counted[i].Machine+"/"+out.Counted[i].Session < out.Counted[j].Machine+"/"+out.Counted[j].Session
	})
	// Bounded: b.mu is held, and every start waits for it; the records stay in memory either way (#5467).
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), s.historyTimeout)
	defer cancel()
	if err := st.PutSetting(wctx, launchersHealthKey, out); err != nil {
		s.logf("launcher health: save: %v", err)
	}
}

// Records lists health by machine and launcher: what works, and the failures that still hold (Unusable). One whose quota
// has reset, or that is too old to count, is left out: every reader took it for a launcher that fails now.
func (s *Domain) Records(ctx context.Context, state, machine string) []LauncherHealth {
	b := &s.health
	b.mu.Lock()
	s.healthLoadLocked(ctx)
	out := []LauncherHealth{}
	for _, r := range b.recs {
		if (state == "" || r.State == state) && (machine == "" || r.Machine == machine) && (r.State == HealthOK || r.Unusable(s.now())) {
			out = append(out, cleanHealth(*r))
		}
	}
	b.mu.Unlock()
	sort.Slice(out, func(i, j int) bool {
		return healthKey(out[i].Machine, out[i].Launcher) < healthKey(out[j].Machine, out[j].Launcher)
	})
	return out
}

// Health is launcher's record on machine.
func (s *Domain) Health(ctx context.Context, machine, launcher string) (LauncherHealth, bool) {
	b := &s.health
	b.mu.Lock()
	defer b.mu.Unlock()
	s.healthLoadLocked(ctx)
	if r := b.recs[healthKey(machine, launcher)]; r != nil {
		return cleanHealth(*r), true
	}
	return LauncherHealth{}, false
}

// cleanHealth is a copy of r whose text is safe to show: records written before the cleanup (an older hub, a raw
// start's error) can still carry terminal escapes and shell startup noise in Postgres, and every list hands them out.
func cleanHealth(r LauncherHealth) LauncherHealth {
	if r.Error != "" {
		r.Error = textfmt.LauncherErrorSummary(r.Error, 400)
	}
	if r.BlockedReason != "" {
		r.BlockedReason = textfmt.Clip(textfmt.OneLine(textfmt.StripTerminalEscapes(r.BlockedReason)), 600)
	}
	return r
}

// CleanCheck cleans a check's answer as it is handed on: a node from before the cleanup still sends the terminal's
// escapes and shell startup noise in it.
func CleanCheck(c *proto.LauncherCheck) {
	if c.Error != "" {
		c.Error = textfmt.LauncherErrorSummary(c.Error, 400)
	}
	c.Answer = textfmt.StripTerminalEscapes(c.Answer)
}

// Unusable: the record says the launcher does not work (its latest result, failed within HealthStale). A usage limit
// whose reset is known holds until that reset, however far off, and no longer. One whose reset is unknown holds
// within HealthStale, and until any of its families' known resets (familyResetAhead).
func (r LauncherHealth) Unusable(now time.Time) bool {
	if r.State == "" || r.State == HealthOK {
		return false
	}
	if reset, ok := r.LimitReset(); ok {
		return now.Before(reset)
	}
	if r.transientStartFailure() {
		return now.Sub(r.CheckedAt) < transientStartHealth
	}
	return now.Sub(r.CheckedAt) < HealthStale || r.familyResetAhead(now)
}

// ModelLimits are the models whose own quota is all that is used up on r's launcher; none when r says the launcher
// itself does not work.
func (r LauncherHealth) ModelLimits() []string {
	if r.Kind != ErrKindUsageLimit || !modelsOnly(r.LimitModels) {
		return nil
	}
	return r.LimitModels
}

// UnusableFor is Unusable for a start that runs model ("": not known, so any failure counts): a single model's used-up
// quota keeps only that model off the launcher, until its own reset; every other failure is the launcher's.
func (r LauncherHealth) UnusableFor(model string, now time.Time) bool {
	limits := r.ModelLimits()
	if !r.Unusable(now) || model == "" || limits == nil {
		return r.Unusable(now)
	}
	resets := r.limitResets()
	return slices.ContainsFunc(limits, func(m string) bool {
		reset, known := resets[m]
		return proto.SameLauncherModel(model, m) && (!known || now.Before(reset))
	})
}

func (r LauncherHealth) transientStartFailure() bool {
	return r.Source == HealthSourceStart && (r.Kind == ErrKindOther || launcherdiag.Message(r.Kind) != nil)
}

// familyResetAhead: r's usage limit has a family whose own reset is known and still ahead (and not past
// HealthLimitMax from the record's evidence). Another family whose reset is unknown makes the limit's reset unknown
// (familiesReset), and that family's evidence goes stale, but it takes nothing from this one: nothing a failure adds
// shortens a limit (foldLimit, #9646).
func (r LauncherHealth) familyResetAhead(now time.Time) bool {
	if r.Kind != ErrKindUsageLimit {
		return false
	}
	for _, t := range r.LimitResets {
		if now.Before(t) && t.Sub(r.CheckedAt) <= HealthLimitMax {
			return true
		}
	}
	return false
}

// LimitReset is when the usage limit r records resets: r failed on the subscription's usage limit, and its reset is
// known and not past HealthLimitMax from when it was recorded.
func (r LauncherHealth) LimitReset() (time.Time, bool) {
	if r.Kind != ErrKindUsageLimit || r.ResetsAt == nil || r.State == HealthOK || r.ResetsAt.Sub(r.CheckedAt) > HealthLimitMax {
		return time.Time{}, false
	}
	return *r.ResetsAt, true
}

// limitModels are the model families r's usage limit holds for; a record from before limit_models has them in its
// error's words.
func (r LauncherHealth) limitModels() []string {
	if len(r.LimitModels) > 0 {
		return r.LimitModels
	}
	return limitFamilies(r.Error)
}

// limitResets are the known resets of r's limitModels, a copy. A record without limit_resets has its known resets_at
// for each family: main's format (no limit_models either, the families in its error's words). A record that has
// families and no limit_resets has no resets_at but from that format, since every family's reset is known whenever
// resets_at is (familiesReset).
func (r LauncherHealth) limitResets() map[string]time.Time {
	out := maps.Clone(r.LimitResets)
	if out == nil {
		out = map[string]time.Time{}
	}
	if len(out) == 0 && r.ResetsAt != nil {
		for _, f := range r.limitModels() {
			out[f] = *r.ResetsAt
		}
	}
	return out
}

// familiesReset is when a limit on families resets: the latest of their resets, nil while any is unknown.
func familiesReset(families []string, resets map[string]time.Time) *time.Time {
	var latest *time.Time
	for _, f := range families {
		t, ok := resets[f]
		if !ok {
			return nil
		}
		if latest == nil || t.After(*latest) {
			latest = &t
		}
	}
	return latest
}

// Unusable is launcher's record on machine when it does not work.
func (s *Domain) Unusable(ctx context.Context, machine, launcher string) (LauncherHealth, bool) {
	r, ok := s.Health(ctx, machine, launcher)
	return r, ok && r.Unusable(s.now())
}

// Older nodes report the check deadline only in the owner's language.
// i18n-ignore: match timeout text reported by older nodes.
var legacyCheckDeadline = lazyre.New(`秒内没有回答`)

// ClassifyLauncherError is the health class of a failure known only by its text: what the CLI or its gateway printed
// (launcherdiag.Class), or an older node's own deadline wording; ErrKindOther for any other. A failure with a
// structured cause is classed by its producer (launcherdiag.Of, HealthObservation.Kind).
func ClassifyLauncherError(text string) string {
	if kind, _ := transcript.GatewayErrorKind(text, time.Time{}); kind == proto.TurnErrorUsageLimit && currentModelLimit.MatchString(text) {
		return ErrKindUsageLimit // a gateway's 403 is an account's refusal otherwise
	}
	if kind := launcherdiag.Class(text); kind != "" {
		return kind
	}
	if legacyCheckDeadline.MatchString(text) {
		return ErrKindTimeout
	}
	return ErrKindOther
}

// HealthLoaded reports whether health records have been successfully loaded.
func (s *Domain) HealthLoaded() bool {
	s.health.mu.Lock()
	defer s.health.mu.Unlock()
	return s.health.loaded
}
