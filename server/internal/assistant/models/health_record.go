package models

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/shannon0321/jarvis/server/internal/launcherdiag"
	"github.com/shannon0321/jarvis/server/internal/lazyre"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
	"github.com/shannon0321/jarvis/server/internal/transcript"
)

// ---- recording ----

var usageLimitModel = lazyre.New(`(?i)\b(opus|sonnet|haiku) limit\b`)

// limitFamilies are the model families whose own usage limit text names ("You've hit your Opus limit").
func limitFamilies(text string) []string {
	var out []string
	for _, m := range usageLimitModel.FindAllStringSubmatch(text, -1) {
		if f := strings.ToLower(m[1]); !slices.Contains(out, f) {
			out = append(out, f)
		}
	}
	return out
}

// limitFamiliesLeft are the families and models of a usage limit that an answer from model does not show over: a
// default model's answer says nothing of another family's quota.
func limitFamiliesLeft(families []string, model string) []string {
	words := strings.FieldsFunc(strings.ToLower(model), func(r rune) bool { return r < 'a' || r > 'z' })
	return slices.DeleteFunc(slices.Clone(families), func(f string) bool {
		return slices.Contains(words, f) || proto.SameLauncherModel(model, f)
	})
}

// currentModelLimit is how a gateway that counts a quota per model says that the one it was asked for has none left.
// i18n-ignore: matches upstream gateway quota error text.
var currentModelLimit = lazyre.New(`(?i)当前模型|\b(?:this|the current) model\b`)

// limitScope is what a usage limit holds for: the model families text names, or model, the one that met it, when text
// says the quota is that model's own. None: the limit is the launcher's.
func limitScope(text, model string) []string {
	if families := limitFamilies(text); len(families) > 0 {
		return families
	}
	if model = proto.NormalizeSessionModel(model, nil); model != "" && currentModelLimit.MatchString(text) {
		return []string{model}
	}
	return nil
}

// modelsOnly: a limit's scope is single models' quotas, which leave the launcher's other models usable. A family's
// limit is the subscription's.
func modelsOnly(scope []string) bool {
	return len(scope) > 0 && !slices.ContainsFunc(scope, func(m string) bool { return m == "opus" || m == "sonnet" || m == "haiku" })
}

// foldLimit merges a usage limit on families (none: the limit names no family), resetting at reset when known, into
// dst's limit, never taking anything away: a family named adds to dst's and its reset only gets later; a family's
// unknown reset stays unknown, whatever another family's is; a limit naming no family makes the known resets no
// earlier. It says whether dst changed.
func foldLimit(dst *LauncherHealth, families []string, reset *time.Time, now time.Time) (changed bool) {
	had, hadResets := dst.limitModels(), dst.limitResets()
	have, resets, agg := slices.Clone(had), maps.Clone(hadResets), dst.ResetsAt
	wide := dst.Kind == ErrKindUsageLimit && len(have) == 0 && !currentModelLimit.MatchString(dst.Error)
	switch {
	case len(families) == 0 && modelsOnly(have):
		have, resets, agg = nil, nil, reset // the launcher's own limit takes in its models'
	case wide && modelsOnly(families): // which it already takes in
	case len(families) == 0 && len(have) == 0:
		agg = laterReset(agg, reset)
	case len(families) == 0:
		for f, t := range resets {
			resets[f] = *laterReset(&t, reset)
		}
	default:
		if len(have) == 0 && reset != nil {
			reset = laterReset(reset, dst.ResetsAt) // the limit that named no family holds until its own reset too
		}
		for _, f := range families {
			if !slices.Contains(have, f) {
				have = append(have, f)
			}
			if t, ok := resets[f]; ok && !t.After(now) {
				delete(resets, f) // its reset came and went: this limit is a new one
			}
			if t, ok := resets[f]; reset != nil && (!ok || reset.After(t)) {
				resets[f] = *reset
			}
		}
	}
	if len(have) > 0 {
		agg = familiesReset(have, resets)
	}
	if len(resets) == 0 {
		resets = nil
	}
	// Compared as read (limitModels, limitResets), so a record of an older format that learns nothing is unchanged.
	changed = !slices.Equal(have, had) || !maps.EqualFunc(resets, hadResets, time.Time.Equal) || !sameReset(agg, dst.ResetsAt)
	dst.LimitModels, dst.LimitResets, dst.ResetsAt = have, resets, agg
	return changed
}

func laterReset(a, b *time.Time) *time.Time {
	if a == nil || b != nil && b.After(*a) {
		return b
	}
	return a
}

func sameReset(a, b *time.Time) bool { return a == b || a != nil && b != nil && a.Equal(*b) }

// HealthObservation is one check's or start's outcome.
type HealthObservation struct {
	OK           bool
	Agent, Model string
	Millis       int
	Error        string
	Source       string
	Kind         string // the error's class when the outcome says it (a start's coded refusal); "": ClassifyLauncherError
	// ResetsAt: a usage limit's reset as the outcome's Source knew it (an Agent's own record of the limit); nil: read
	// off Error's words.
	ResetsAt *time.Time
	// At: when the outcome happened, when that was before it is recorded (an Agent's turn whose usage limit has no
	// known reset: its transcript's time, launcherLimitTurnSettled); zero: now. The record's evidence is that old.
	At time.Time
	// Observed is the record as read before a probe (nil: not a probe's result); a later version of it (another check
	// time or rev) makes that probe's result obsolete.
	Observed *LauncherHealth
}

// Where a result comes from (LauncherHealth.Source).
const (
	HealthSourceCheck = "check" // launchers.check, in the node's login shell
	HealthSourceStart = "start" // an agent's start, in a terminal tab
	// HealthSourceSession: an agent's own turn with the launcher ended on the subscription's usage limit
	// (launcherLimitTurnEnded). Nothing was run for it: no check, no repair.
	HealthSourceSession = "session"
)

// terminalBlockedReason is why a launcher the terminal cannot run is blocked: no repair reaches the terminal's startup files.
const terminalBlockedReason = "not available in this computer's terminal: its shell reads other startup files than the login shell " +
	"Persona lists and checks launchers in (another shell, a container, an rc file that returns early). Define the launcher where " +
	"the terminal's shell reads it, or add it to Persona as a model provider; a start with it that works clears this"

// RecordHealth keeps r as launcher's latest on machine; the apps are told when its state changes, or when it fails after
// the failure on file no longer held.
//
// A usage limit in force changes only by the design table in docs/server/launcher-health.md ("Usage-limit record
// rules", #9386): a failure folds into it (foldLimit), a pass clears its answering model's families, an older result
// only folds, any other failure leaves it, and every change advances the record's rev.
func (s *Domain) RecordHealth(ctx context.Context, machine, launcher string, r HealthObservation) LauncherHealth {
	b := &s.health
	b.mu.Lock()
	s.healthLoadLocked(ctx)
	key := healthKey(machine, launcher)
	rec := b.recs[key]
	now := s.now().UTC()
	limited := rec != nil && rec.Kind == ErrKindUsageLimit && rec.Unusable(s.now())
	// The raw error is what the terminal or the CLI printed, colour, prompt marks and shell startup noise included:
	// clean it once, before anything reads its words (the classification among them).
	cleanErr := r.Error
	if cleanErr != "" {
		cleanErr = textfmt.LauncherErrorSummary(cleanErr, 400)
	}
	kind := ""
	if !r.OK {
		if kind = r.Kind; kind == "" {
			kind = ClassifyLauncherError(cleanErr)
		}
	}
	keep := func(changed bool) LauncherHealth {
		var out LauncherHealth
		if rec != nil {
			out = *rec
		}
		if changed {
			b.rev++
			rec.rev, out.rev = b.rev, b.rev
			s.healthSaveLocked(ctx)
		}
		b.mu.Unlock()
		return out
	}
	at := now // when r happened (HealthObservation.at)
	if !r.At.IsZero() && r.At.Before(now) {
		at = r.At.UTC()
	}
	if o := r.Observed; o != nil && (rec == nil && !o.CheckedAt.IsZero() || rec != nil && (!rec.CheckedAt.Equal(o.CheckedAt) || rec.rev != o.rev)) {
		return keep(limited && kind == ErrKindUsageLimit && foldLimit(rec, limitScope(cleanErr, r.Model), limitResetOf(r, now), now))
	}
	if limited && !r.OK && kind != ErrKindUsageLimit {
		return keep(false)
	}
	if r.OK && limited {
		if have := rec.limitModels(); len(limitFamiliesLeft(have, r.Model)) > 0 {
			left, resets := limitFamiliesLeft(have, r.Model), rec.limitResets()
			shrunk := len(left) < len(have)
			if shrunk {
				maps.DeleteFunc(resets, func(f string, _ time.Time) bool { return !slices.Contains(left, f) })
				if len(resets) == 0 {
					resets = nil
				}
				rec.LimitModels, rec.LimitResets, rec.ResetsAt = left, resets, familiesReset(left, resets)
				rec.CheckedAt, rec.Source = now, r.Source
			}
			return keep(shrunk)
		}
	}
	if rec == nil {
		rec = &LauncherHealth{Machine: machine, Launcher: launcher}
		b.recs[key] = rec
	}
	before, old := rec.State, *rec
	if before != "" && before != HealthOK && !rec.Unusable(now) {
		before = "lapsed" // counted as usable since (Unusable): a new failure is a change of its own
	}
	if r.Source != HealthSourceStart && rec.Kind == ErrKindNotInTerminal && rec.Unusable(s.now()) {
		// The check runs in the login shell, where the launcher works; the terminal is what cannot run it. Only a
		// start says otherwise (#1642): a session already running says nothing of a new terminal tab.
		return keep(false)
	}
	rec.CheckedAt, rec.Source, rec.Millis = at, r.Source, r.Millis
	if limited && old.CheckedAt.After(at) {
		rec.CheckedAt = old.CheckedAt // folded into a limit with newer evidence: its evidence is still that new
	}
	if r.Agent != "" {
		rec.Agent = r.Agent
	}
	rec.ResetsAt, rec.LimitModels, rec.LimitResets = nil, nil, nil
	if r.OK {
		rec.State, rec.Kind, rec.Error, rec.Fails, rec.Repairs, rec.BlockedReason = HealthOK, "", "", 0, 0, ""
		rec.MissingFails = 0
		rec.Model = r.Model
	} else {
		rec.Fails++
		if s.missingCode(cleanErr) == proto.CodeClaudeMissing {
			rec.MissingFails++
		} else {
			rec.MissingFails = 0
		}
		rec.Error = textfmt.Clip(textfmt.OneLine(cleanErr), 400)
		rec.Kind = kind
		switch {
		case rec.Kind == ErrKindNotInTerminal:
			rec.State, rec.BlockedReason = HealthBlocked, terminalBlockedReason
		case rec.Kind == ErrKindUsageLimit:
			// The request reached the subscription. Its quota limit supersedes an earlier error.
			rec.State, rec.BlockedReason = HealthFailing, ""
			merged := LauncherHealth{}
			if limited {
				merged = old
			}
			foldLimit(&merged, limitScope(cleanErr, r.Model), limitResetOf(r, at), now)
			rec.LimitModels, rec.LimitResets, rec.ResetsAt = merged.LimitModels, merged.LimitResets, merged.ResetsAt
		case rec.State == "" || rec.State == HealthOK:
			rec.State = HealthFailing
		}
	}
	b.rev++
	rec.rev = b.rev
	out := *rec
	s.healthSaveLocked(ctx)
	b.mu.Unlock()
	if before != out.State {
		s.healthChanged(ctx, out, before)
	}
	return out
}

// healthChanged logs a launcher's new state and tells the apps (an event, not a push).
func (s *Domain) healthChanged(ctx context.Context, r LauncherHealth, before string) {
	if before == "" {
		before = "new"
	}
	if r.State == HealthOK {
		s.logf("launcher health: %s on %s: %s → ok", r.Launcher, r.Machine, before)
	} else {
		s.logf("launcher health: %s on %s: %s → %s (%s: %s)", r.Launcher, r.Machine, before, r.State, r.Kind, textfmt.Clip(r.Error, 160))
	}
	s.changes.HealthChanged(ctx, r)
}

// RecordStartFailure: a dropped link, refused request, stalled agent or a start whose own wait ran out says nothing
// about launcher health. An actual terminal or launcher failure is recorded as observed.
func (s *Domain) RecordStartFailure(ctx context.Context, machine, launcher string, err error) {
	if err == nil || launcher == "" || proto.IsExternalLauncher(launcher) || s.startTransportError(err) || StartRefused(err) || StartStalled(err) {
		return
	}
	if StartWaitEnded(err) {
		// A failing record here would stand until someone rechecked by hand, and refuse every fixed-machine start.
		s.logf("launcher health: %s on %s: start ended without an answer (%v); not counted against the launcher", launcher, machine, err)
		return
	}
	if TerminalMissing(err) {
		s.RecordHealth(ctx, machine, launcher, HealthObservation{Error: err.Error(), Source: HealthSourceStart, Kind: ErrKindNotInTerminal})
		return
	}
	s.RecordHealth(ctx, machine, launcher, HealthObservation{Error: err.Error(), Source: HealthSourceStart, Kind: launcherdiag.Of(err)})
}

// A successful start clears startup conflicts and terminal failures. Model and quota failures need other evidence.
func (s *Domain) RecordStartSuccess(ctx context.Context, machine, launcher string) {
	if launcher == "" {
		launcher = "claude"
	}
	if r, ok := s.Health(ctx, machine, launcher); ok && (r.Kind == ErrKindNotInTerminal || r.transientStartFailure()) {
		s.RecordHealth(ctx, machine, launcher, HealthObservation{OK: true, Source: HealthSourceStart, Observed: &r})
	}
}

// RecordTestPassed: the apps' Test availability (POST /api/v1/launchers/{name}/check) passed for launcher on machine.
// It runs the same launchers.check a health check does, so a record of the launcher failing there is taken back to ok
// as a passing check would (#1838); RecordHealth keeps a not_in_terminal record, which only a start clears. Without a
// failing record nothing is kept (a launcher the checks do not cover gets no entry), and a failed Test is not recorded:
// the checks and the starts judge failures, and testing a launcher still being set up must not move starts off it.
//
// It returns the record as it stands, which the next result of the same Test is observed against.
func (s *Domain) RecordTestPassed(ctx context.Context, machine, launcher string, res proto.LauncherCheck, observed LauncherHealth) LauncherHealth {
	if r, ok := s.Health(ctx, machine, launcher); !ok || r.State == HealthOK {
		return observed
	}
	return s.RecordHealth(ctx, machine, launcher, HealthObservation{OK: true, Agent: res.Agent, Model: res.Model, Millis: res.Millis, Source: HealthSourceCheck, Observed: &observed})
}

// ForgetFailures drops launcher's failure records on every machine after its setup changed (#1838): it counts
// as never checked there again, until the next check or start says otherwise. Two records stay, as the health rules
// keep them: not_in_terminal (the terminal's shell is not the provider's; only a start clears it) and a usage limit
// with a known reset (it holds until then).
func (s *Domain) ForgetFailures(ctx context.Context, launcher string) {
	b := &s.health
	b.mu.Lock()
	s.healthLoadLocked(ctx)
	var dropped []string
	for key, r := range b.recs {
		if r.Launcher != launcher || r.State == HealthOK || r.Kind == ErrKindNotInTerminal {
			continue
		}
		if _, limited := r.LimitReset(); limited && r.Unusable(s.now()) {
			continue
		}
		delete(b.recs, key)
		dropped = append(dropped, r.Machine)
	}
	if len(dropped) > 0 {
		s.healthSaveLocked(ctx)
	}
	b.mu.Unlock()
	if len(dropped) > 0 {
		slices.Sort(dropped)
		s.logf("launcher health: %s: setup changed, failure records dropped on %s", launcher, strings.Join(dropped, ", "))
	}
}

// limitResetOf is when the usage limit r failed on resets, as r's source knew it or as its words say (At: when it
// was recorded); nil when unknown or further off than HealthLimitMax.
func limitResetOf(r HealthObservation, at time.Time) *time.Time {
	reset := time.Time{}
	if r.ResetsAt != nil {
		reset = *r.ResetsAt
	} else if t, ok := transcript.UsageLimitReset(r.Error, at); ok {
		reset = t
	}
	if reset.IsZero() || reset.Sub(at) > HealthLimitMax {
		return nil
	}
	reset = reset.UTC()
	return &reset
}

func (s *Domain) ObserveLimit(ctx context.Context, machine, launcher string, lim proto.Session, reset time.Time) {
	if lim.TurnErrorKind != proto.TurnErrorUsageLimit || lim.TurnError == "" {
		return
	}
	now := s.now()
	res := HealthObservation{Error: lim.TurnError, Model: lim.Model, Source: HealthSourceSession, Kind: ErrKindUsageLimit}
	if !reset.IsZero() && reset.Sub(now) <= HealthLimitMax {
		if !reset.After(now) {
			return // the limit it met is over
		}
		res.ResetsAt = &reset
	} else {
		// No reset known, or one too far off to be read right (limitResetOf): the turn's families are limited with an
		// unknown reset (#9646), and its evidence is as old as the turn. It goes stale as any failure without a reset
		// does, HealthStale after the turn: a turn the hub reads late says that much less of the quota now, and one
		// older than that says nothing.
		res.At = lim.UpdatedAt
		if res.At.IsZero() || res.At.After(now) {
			res.At = now
		}
		if now.Sub(res.At) >= HealthStale {
			return
		}
	}
	// Avoid refreshing an unchanged quota limit. A turn with an unknown reset is new while that family's evidence
	// is stale (another family's known reset can still hold the record,
	// familyResetAhead): the turn's families hold on that evidence alone.
	if r, found := s.Health(ctx, machine, launcher); found && r.Kind == ErrKindUsageLimit && r.Unusable(s.now()) &&
		!foldLimit(&r, limitScope(lim.TurnError, lim.Model), res.ResetsAt, now) && (res.ResetsAt != nil || s.now().Sub(r.CheckedAt) < HealthStale) {
		return
	}
	s.RecordHealth(ctx, machine, launcher, res)
}

// TerminalMissing: err is the node's refusal of a start whose new terminal tab could not run the launcher or its claude
// (launcher_missing / claude_missing with where "terminal", node/shellmiss.go, #1642).
func TerminalMissing(err error) bool {
	var re *rpc.Error
	if !errors.As(err, &re) || (re.Code != proto.CodeLauncherMissing && re.Code != proto.CodeClaudeMissing) {
		return false
	}
	var data struct {
		Where string `json:"where"`
	}
	return json.Unmarshal(re.Data, &data) == nil && data.Where == "terminal"
}

// startRequestErr are the node's answers to a session.start it would not run, whatever the launcher (node/control.go
// checkStart and start, node/model_config.go check): a directory that is not there, a bad name, mode, effort or model.
// i18n-ignore: match start refusals reported by older nodes.
var startRequestErr = lazyre.New(`^directory .* does not exist$|^invalid launcher |^invalid session id |^invalid model$|^unknown permission mode |^unknown effort level |^unsupported agent type |^permission mode and effort are only supported for Claude starts|^普通 Agent 的启动只支持|^新建 Codex 的思考强度由其启动器管理`)

// startRefusalCodes are the node's (and the hub's) coded refusals of the request itself (node/control.go,
// node/codex_start.go, node/openelsewhere.go…). Codes about the machine's state (engine_missing, runtime_away,
// not_running) are not here: the launcher cannot run there now, and a task may go elsewhere.
var startRefusalCodes = []string{"draining", "codex_needs_prompt", "codex_resume", "codex_read_only", "open_elsewhere", "runtime_session",
	proto.CodeResumeUnknown, proto.CodeNoFolder, proto.CodeWorkdirGone, "identity_conflict", "ultracode_unsupported", "readonly_unsupported", proto.CodeDirectoryUntypable, proto.CodeNodeOutdated,
	proto.CodeAgyCompanionOffline, proto.CodeLauncherOutOfScope, proto.CodeLauncherOwnService}

// StartRefused: the start failed on the request, not the launcher: the node checked it and said no before running
// anything (one of startRefusalCodes, or of startRequestErr).
func StartRefused(err error) bool {
	var re *rpc.Error
	if !errors.As(err, &re) {
		return false
	}
	if re.Code != "" {
		return slices.Contains(startRefusalCodes, re.Code)
	}
	return startRequestErr.MatchString(re.Message)
}

// StartWaitEnded: the start's own context ran out or was cancelled before the node answered (its link stuck, a node
// that never replied within taskStartTimeout), here or on the hub that relayed the call (an uncoded rpc.Error with the
// context's words). The hub stopped waiting and learned nothing of the launcher. A node's own words about a timeout
// ("session.start: context deadline exceeded", ErrKindTimeout) are not this and still count.
func StartWaitEnded(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return true
	}
	var re *rpc.Error
	return errors.As(err, &re) && re.Code == "" &&
		(re.Message == context.DeadlineExceeded.Error() || re.Message == context.Canceled.Error())
}

// StartStalled is a node's coded timeout after opening the agent, or a start that ended in the new tab's shell before
// the launcher ran (a startup question, a start line the shell did not take; node/shellsettle.go, #2570): none says
// anything of the launcher. Text from older nodes deliberately keeps the previous failure handling; guessing from
// translated messages could suppress genuine launcher failures.
func StartStalled(err error) bool {
	var re *rpc.Error
	return errors.As(err, &re) && (re.Code == proto.CodeAgentStartStalled || re.Code == proto.CodeShellWaiting ||
		re.Code == proto.CodeStartLineRejected)
}
