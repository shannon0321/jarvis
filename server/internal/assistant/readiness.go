package assistant

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistant/recovery"
	"github.com/shannon0321/jarvis/server/internal/assistant/usagelimit"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/compat"
	"github.com/shannon0321/jarvis/server/internal/harnesspolicy"
	"github.com/shannon0321/jarvis/server/internal/i18n"
	"github.com/shannon0321/jarvis/server/internal/nodeproto"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
)

// The main conversation's readiness (5.1): whether it can answer now and, when not, the first
// thing missing, for the clients' setup card and checklist. Three steps in a fixed order: the computer it runs on,
// the model / detected CLI there, and a first answer. Everything comes from what the assistant already knows (the
// machines, the detected or configured launcher in effect, the main conversation's last turn, the launcher checks)
// plus claude.auth_status when the active launcher runs Claude Code. No tokens are spent unless the client asks for
// a probe. The last result and the user's "Later" are kept in the settings (readinessKey).

// readinessKey is the setting the readiness record is kept in.
const readinessKey = "assistant.readiness"

var (
	// readinessProbeReuse: a probe asked for again this soon gets the last one's result (each one spends tokens).
	readinessProbeReuse = 30 * time.Second
	// readinessClaudeRetry: how soon a signed-out or unanswered claude.auth_status is asked again.
	readinessClaudeRetry = time.Minute
	// readinessAuthFresh: how long a launcher's sign-in status (claude.auth_status) is used before it is asked again
	// (also an old node's unknown method). Signed out, or not answered (a failed ask, a timeout, unreadable output), it
	// is asked again after readinessClaudeRetry: in setup mode nothing else comes to say the user has signed in since.
	readinessAuthFresh = 10 * time.Minute
	// How long a readiness request waits for the node's auth status before answering.
	readinessWaitGet = 12 * time.Second
)

// Readiness modes, step ids and states.
const (
	ReadinessFull     = "full"
	ReadinessSetup    = "setup"
	ReadinessChatOnly = "chat_only" // P1: not answered yet

	StepComputer     = "computer"
	StepModel        = "model"
	StepFirstMessage = "first_message"

	StepOK       = "ok"
	StepTodo     = "todo"
	StepProblem  = "problem"
	StepChecking = "checking"
	StepUnknown  = "unknown"
	StepSkipped  = "skipped"
)

// Step codes the readiness has beyond proto's.
const (
	codeNodeUnreachable = "node_unreachable"
	codeNodeOutdated    = "node_outdated"
	codeNoModel         = "no_model"
	codeModelUnverified = "model_unverified"
	codeNeverTried      = "never_tried"
)

// Readiness is GET /api/v1/assistant/readiness's answer.
type Readiness struct {
	Version     int                   `json:"version"`
	Mode        string                `json:"mode"`
	Ready       bool                  `json:"ready"`
	Next        *string               `json:"next"`    // the first step not ok or skipped; null when there is none
	Machine     *ReadinessMachine     `json:"machine"` // the main conversation's machine; null when there is none
	Launcher    string                `json:"launcher"`
	Steps       []ReadinessStep       `json:"steps"`
	Suggestions []ReadinessSuggestion `json:"suggestions"`
	// Probe is the one-word check's result, only with ?probe=1 (and a machine to run it on).
	Probe     *proto.LauncherCheck `json:"probe,omitempty"`
	Dismissed bool                 `json:"dismissed"`
	CheckedAt time.Time            `json:"checked_at"`
}

// ReadinessMachine names the main conversation's machine.
type ReadinessMachine struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}

// ReadinessStep is one step: its state, and when it is todo or a problem the code, the words and what to do.
type ReadinessStep struct {
	ID         string            `json:"id"`
	State      string            `json:"state"`
	Code       string            `json:"code,omitempty"`
	Machine    string            `json:"machine,omitempty"`
	Launcher   string            `json:"launcher,omitempty"`
	Version    string            `json:"version,omitempty"` // Claude Code's, when known
	Title      string            `json:"title,omitempty"`
	Detail     string            `json:"detail,omitempty"`
	Occurrence string            `json:"occurrence,omitempty"` // rate_limited: main turn time, health-only reset window, or newest evidence time
	Action     *ReadinessAction  `json:"action,omitempty"`
	AltActions []ReadinessAction `json:"alt_actions,omitempty"`
}

// ReadinessAction is a button: its id names what the client opens (add_computer, connect_model…).
type ReadinessAction struct {
	ID string `json:"id"`
}

// ReadinessSuggestion is an example question for the main conversation's first screen: a local one opens the
// client's own help and is not sent to the model; needs are the system permissions sending it will ask for.
type ReadinessSuggestion struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Prompt string `json:"prompt,omitempty"`
	Local  bool   `json:"local,omitempty"`
}

// readinessRecord is what readinessKey holds.
type readinessRecord struct {
	Dismissed   bool       `json:"dismissed"`
	DismissedAt *time.Time `json:"dismissed_at,omitempty"`
	// Probe is the last probe's result, for the machine, launcher and model it ran with.
	Probe *readinessProbe `json:"probe,omitempty"`
	// Success is completed main-chat evidence, independent of the process remaining online.
	Success *readinessSuccess `json:"success,omitempty"`
	// Start is the last coded refusal of a start (claude_missing, launcher_missing), cleared by a start that went.
	Start *readinessStart `json:"start,omitempty"`
	// AnsweredAt: the main conversation answered once (first_message stays ok after it).
	AnsweredAt *time.Time `json:"answered_at,omitempty"`
	// Last is the last readiness worked out (without suggestions and probe).
	Last *Readiness `json:"last,omitempty"`
	// RoutinesWaiting: since then scheduled runs were skipped for not being ready; the first one that goes again
	// clears it and notes it in the main conversation (schedule_ready.go).
	RoutinesWaiting *time.Time `json:"routines_waiting,omitempty"`
}

type readinessProbe struct {
	Machine  string `json:"machine"`
	Launcher string `json:"launcher"`
	// Model and Effort are what the main conversation's next turn ran with ("" the launcher's default); Targeted says
	// the probe checked that turn (readiness_probe_target.go), not the launcher's default of an older manager.
	Model    string              `json:"model,omitempty"`
	Effort   string              `json:"effort,omitempty"`
	Targeted bool                `json:"targeted,omitempty"`
	At       time.Time           `json:"at"`
	Check    proto.LauncherCheck `json:"check"`
}

type readinessStart struct {
	Machine  string    `json:"machine"`
	Launcher string    `json:"launcher"`
	Code     string    `json:"code"`
	Detail   string    `json:"detail,omitempty"`
	At       time.Time `json:"at"`
}

// claudeAuth is a launcher's sign-in status on a machine as its node's claude.auth_status found it.
type claudeAuth struct {
	known bool // the node answered (an old one has no such method)
	old   bool // the node has no claude.auth_status: asked again only after readinessAuthFresh
	st    proto.ClaudeAuthStatus
	at    time.Time
}

// readinessBook keeps the record (read once from the settings) and Claude launchers' sign-in status.
type readinessBook struct {
	mu      sync.Mutex
	loaded  bool
	rec     readinessRecord
	probing chan struct{} // closed when the probe on its way is done

	auth   map[string]claudeAuth    // by machine + "/" + launcher
	authIn map[string]chan struct{} // the questions on their way, closed when done
}

// readinessLoadLocked reads the record once (with no database, or one that does not answer, it starts empty and
// is read again next time).
func (s *Service) readinessLoadLocked(ctx context.Context) {
	b := &s.ready
	if b.loaded {
		return
	}
	st := s.store()
	if st == nil {
		b.loaded = true
		return
	}
	var rec readinessRecord
	if _, err := st.Setting(ctx, readinessKey, &rec); err != nil {
		s.logf("assistant: readiness: %v", err)
		return
	}
	b.rec, b.loaded = rec, true
}

// readinessUpdate changes the record with fn and saves it.
func (s *Service) readinessUpdate(ctx context.Context, fn func(*readinessRecord)) error {
	b := &s.ready
	b.mu.Lock()
	defer b.mu.Unlock()
	s.readinessLoadLocked(ctx)
	st := s.store()
	if !b.loaded && st != nil {
		// The record could not be read: writing fn's change over an empty one would wipe what is kept.
		return errors.New("assistant readiness: the record could not be read")
	}
	fn(&b.rec)
	if st != nil {
		return st.PutSetting(ctx, readinessKey, b.rec)
	}
	return nil
}

func (s *Service) readinessRecordNow(ctx context.Context) readinessRecord {
	b := &s.ready
	b.mu.Lock()
	defer b.mu.Unlock()
	s.readinessLoadLocked(ctx)
	return b.rec
}

// startRefused: a start on machine with launcher was refused with err (nil: it went). A coded refusal that says
// Claude Code or the launcher is missing is remembered for the claude step; a start that went clears it.
func (s *Service) startRefused(ctx context.Context, machine, launcher string, err error) {
	var re *rpc.Error
	coded := errors.As(err, &re) && (re.Code == proto.CodeClaudeMissing || re.Code == proto.CodeLauncherMissing)
	if err != nil && !coded {
		return
	}
	s.recovery.StartRefused(ctx, machine, launcher, re) // a change of the main conversation's setup on probation goes back
	cur := s.readinessRecordNow(ctx).Start
	if err == nil && (cur == nil || cur.Machine != machine || cur.Launcher != launcher) {
		return // nothing to clear: no write on every start
	}
	if uerr := s.readinessUpdate(ctx, func(r *readinessRecord) {
		r.Start = nil
		if coded {
			r.Start = &readinessStart{Machine: machine, Launcher: launcher, Code: re.Code, Detail: re.Message, At: time.Now().UTC()}
		}
	}); uerr != nil {
		s.logf("assistant: readiness: %v", uerr)
	}
}

// clearStart forgets the remembered refusal st (when it is still the one kept).
func (s *Service) clearStart(ctx context.Context, st readinessStart) {
	if err := s.readinessUpdate(ctx, func(r *readinessRecord) {
		if r.Start != nil && r.Start.At.Equal(st.At) {
			r.Start = nil
		}
	}); err != nil {
		s.logf("assistant: readiness: %v", err)
	}
}

// ---- the routes ----

func (s *Service) readinessRoutes() {
	s.handle("GET /api/v1/assistant/readiness", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("probe")
		// A probe spends tokens: only a full device starts one (the hub relays this route for full devices alone).
		probe := (q == "1" || q == "true") && fullRole(r)
		apierr.WriteJSON(w, s.readiness(r.Context(), probe, readinessWaitGet))
	})
}

// ---- working it out ----

// readinessEvidence is what something said of the model lately: it answered (ok), or failed with text (or, said
// outright, code).
type readinessEvidence struct {
	at         time.Time
	ok         bool
	text       string
	code       string
	occurrence string
}

// readiness works out the main conversation's readiness; probe runs the one-word check first (or reuses one made in
// the last readinessProbeReuse); wait bounds how long it waits for the node's auth check.
func (s *Service) readiness(ctx context.Context, probe bool, wait time.Duration) Readiness {
	lang := s.requestCtxLang(ctx)
	v := s.settings(ctx)
	out := Readiness{Version: 1, CheckedAt: time.Now().UTC().Truncate(time.Second)}

	d, has := s.device(ctx, v.MachineID)
	pending := false
	if !has || v.MachineID == "" {
		d, pending = s.pendingAssistantMachine(ctx)
		has = pending
	}
	computer := ReadinessStep{ID: StepComputer, State: StepOK}
	switch {
	case pending:
		computer = s.readinessStep(lang, StepComputer, StepTodo, proto.CodeMachinePending, d.Name, "", "confirm_computer")
	case !has:
		computer = s.readinessStep(lang, StepComputer, StepTodo, proto.CodeNoMachine, "", "", "add_computer")
	case !d.Online && !d.Reachable:
		computer = s.readinessStep(lang, StepComputer, StepProblem, codeNodeUnreachable, d.Name, "", "wake_computer")
	case d.Version != "" && !d.ModelConfiguration: // a node from before Model configuration cannot run the main conversation's model
		computer = s.readinessStep(lang, StepComputer, StepProblem, codeNodeOutdated, d.Name, "", "")
	}
	if has {
		out.Machine = &ReadinessMachine{ID: d.ID, Name: d.Name}
		computer.Machine = d.ID
	}
	out.Steps = append(out.Steps, computer)

	if computer.State != StepOK {
		out.Launcher = s.mainLauncherNow(ctx)
		for _, id := range []string{StepModel, StepFirstMessage} {
			out.Steps = append(out.Steps, ReadinessStep{ID: id, State: StepUnknown})
		}
	} else {
		// Discover what CLIs are actually installed on this computer before resolving the default launcher.
		if d.Online && !s.hasLauncherSnapshot(ctx, d.ID) {
			s.zshrcLaunchers(ctx, true, d.ID)
			v = s.settings(ctx)
		}
		launcher := s.mainLauncherNow(ctx)
		out.Launcher = launcher
		// The steps after the computer are of the launcher the main conversation's next turn runs: its kept pick's
		// when that is on another launcher than Main chat's, which "Try it" checks too (readinessTurnLauncher).
		turn := s.readinessTurnLauncher(ctx, d.ID, launcher)
		runsClaude := s.launcherRunsClaude(ctx, d.ID, turn)
		if runsClaude {
			s.askAhead(d.ID, turn)
		}
		if probe && turn != "" {
			out.Probe = s.readinessProbe(ctx, d.ID, v)
		}
		deadline := time.Now().Add(wait)
		rec := s.readinessRecordNow(ctx)
		main, hasMain := s.readinessMain(ctx, d.ID, v.Main)
		var auth claudeAuth
		if runsClaude {
			auth, _ = s.claudeAuthStatus(ctx, d.ID, turn, time.Until(deadline))
		}
		model, _ := s.readinessModel(ctx, lang, d, launcher, turn, rec, main, hasMain, auth)
		first := s.readinessFirst(ctx, lang, d, rec, v, main, hasMain)
		// One button for the try: the first message's step offers it, and every client shows the try's spinner and
		// answer there, so an unverified model step that would offer the same leaves it to that step (#6317). Once the
		// first message is ok, the model step keeps its own.
		if model.Action != nil && model.Action.ID == "test_assistant" && first.Action != nil && first.Action.ID == "test_assistant" {
			model.Action = nil
		}
		out.Steps = append(out.Steps, model, first)
	}

	out.Mode = ReadinessFull
	for _, st := range out.Steps {
		if st.ID != StepFirstMessage && readinessBlocks(st) {
			out.Mode = ReadinessSetup
		}
		if out.Next == nil && st.State != StepOK && st.State != StepSkipped {
			id := st.ID
			out.Next = &id
		}
	}
	out.Ready = out.Mode == ReadinessFull
	out.Suggestions = readinessSuggestions(lang, out.Mode)
	rec := s.readinessRecordNow(ctx)
	out.Dismissed = rec.Dismissed
	s.readinessKeep(ctx, out, rec.Last)
	return out
}

// readinessBlocks: the step keeps the main conversation from answering (mode setup). A rate limit passes by itself;
// a session refusal fallback says nothing about the configured model a new conversation will use.
func readinessBlocks(st ReadinessStep) bool {
	switch st.State {
	case StepTodo:
		return true
	case StepProblem:
		return st.Code != proto.TurnErrorRateLimited && st.Code != proto.TurnErrorModelFallbackUnavailable &&
			st.Code != proto.TurnErrorToolSearchUnsupported && // the node already loads every tool there: a retry works
			st.Code != proto.TurnErrorImagesTooLarge && // conversation pictures are over the limit, not a model-setup issue
			st.Code != proto.TurnErrorUpstreamUnavailable // temporary upstream outage: never lock the composer (#13372)
	}
	return false
}

// readinessKeep saves the result when it differs from the last one (the request time aside), so that a client opening the
// Persona tab does not write the database each time. Evidence timestamps are retained: a later failure is a real change.
func (s *Service) readinessKeep(ctx context.Context, r Readiness, last *Readiness) {
	r.Suggestions, r.Probe = nil, nil
	if last != nil {
		a, b := *last, r
		a.CheckedAt, b.CheckedAt, a.Dismissed, b.Dismissed = time.Time{}, time.Time{}, false, false
		ja, _ := json.Marshal(a)
		jb, _ := json.Marshal(b)
		if string(ja) == string(jb) {
			return
		}
	}
	if err := s.readinessUpdate(ctx, func(rec *readinessRecord) { rec.Last = &r }); err != nil {
		s.logf("assistant: readiness: %v", err)
	}
}

// readinessMain is the main conversation as its machine lists it (decorated: its turn error read off its last words).
func (s *Service) readinessMain(ctx context.Context, machine, main string) (proto.Session, bool) {
	if main == "" {
		return proto.Session{}, false
	}
	var list []proto.Session
	if s.fleetOn() {
		if m, ok := s.fleetMachine(machine); ok {
			if sess, found := s.nodeSession(m.ID, main); found && m.isAssistant(sess) {
				// Readiness needs one headless conversation, not a decorated
				// and serialized copy of every coding session on the machine.
				list = s.decorateInventory(m.ID, []proto.Session{sess}, false)
			}
		}
	}
	if list == nil {
		list, _ = s.sessions(ctx, machine)
	}
	for _, sess := range list {
		if sess.SessionID == main {
			if text, kind := turnError(sess); text != "" && sess.TurnError == "" {
				sess.TurnError, sess.TurnErrorKind = text, kind
			}
			sess.TurnErrorCode = sessionTurnErrorCode(sess)
			putUpstreamTurn(&sess, s.upstreamMarks(machine))
			return sess, true
		}
	}
	return proto.Session{}, false
}

// answeredWell: the session's latest turn ended with an answer, not an error.
func answeredWell(sess proto.Session) bool {
	return (sess.State == proto.StateIdle || sess.State == proto.StateUnread) && sess.TurnError == "" &&
		strings.TrimSpace(sess.LastText) != ""
}

// readinessModel is the model step of launcher, the one the main conversation's next turn runs (readinessTurnLauncher;
// Main chat's is mainLauncher), from the newest of what is known: the last probe of that turn, the main
// conversation's last turn, the launcher's health record, Claude Code's sign-in status. ok reports that the newest said
// it answered (or that Claude Code is signed in to claude.ai). Signed in with a key or a gateway's token says nothing
// of whether the key works: no evidence, but an unknown step says what it runs on. The conversation's last turn counts
// on launcher, and on Main chat's launcher it ran on before a pick moved it to launcher: that failure stands, as one on
// readinessModel is the model step of launcher, the one the main conversation's next turn runs (readinessTurnLauncher;
// Main chat's is mainLauncher), from the newest of what is known: whether a CLI/model is available on d, the last probe
// of that turn, the main conversation's last turn, the launcher's health record, and Claude Code's sign-in status when
// running Claude. ok reports that the newest said it answered (or that Claude Code is signed in to claude.ai).
func (s *Service) readinessModel(ctx context.Context, lang i18n.Lang, d Device, mainLauncher, launcher string, rec readinessRecord,
	main proto.Session, hasMain bool, auth claudeAuth) (ReadinessStep, bool) {
	if launcher == "" {
		st := s.readinessStep(lang, StepModel, StepTodo, codeNoModel, d.Name, "", "connect_model")
		st.Machine = d.ID
		return st, false
	}
	var ev []readinessEvidence
	binding, fingerprint := s.readinessModelScope(ctx, launcher)
	hasMain = hasMain && (main.Launcher == "" || main.Launcher == launcher || main.Launcher == mainLauncher)
	if success := rec.Success; success != nil && success.Machine == d.ID && success.Launcher == launcher &&
		fingerprint != "" && success.Fingerprint == fingerprint {
		ev = append(ev, readinessEvidence{at: success.At, ok: true})
	}
	if p := rec.Probe; p != nil {
		if e, ok := s.readinessProbeEvidence(ctx, *p, d.ID, launcher, binding, hasMain && main.TurnError != ""); ok {
			ev = append(ev, e)
		}
	}
	if hasMain {
		switch {
		case main.TurnError != "":
			ev = append(ev, readinessEvidence{at: main.UpdatedAt, text: main.TurnError, code: sessionTurnErrorCode(main)})
		case s.readinessReplySucceeded(ctx, d.ID, launcher, main, binding, fingerprint, rec.Success):
			ev = append(ev, readinessEvidence{at: main.UpdatedAt, ok: true})
			s.keepReadinessSuccess(ctx, readinessSuccess{Machine: d.ID, Launcher: launcher,
				Fingerprint: fingerprint, At: main.UpdatedAt})
		}
	}
	// A launcher only the terminal cannot run says nothing of the main conversation, which runs in the login shell.
	if h, ok := s.launcherHealth(ctx, d.ID, launcher); ok && h.State != "" && h.Kind != errKindNotInTerminal {
		switch {
		case h.Kind == errKindUsageLimit:
			// The subscription's limit, used up: it recovers on its own, and says nothing once it reset.
			if _, bad := s.launcherUnusableFor(ctx, d.ID, launcher, main.Model); bad {
				occurrence := h.CheckedAt.UTC().Format(time.RFC3339Nano)
				if reset, ok := h.LimitReset(); ok {
					occurrence = reset.UTC().Format(time.RFC3339Nano) // repeated checks of one reset window are one occurrence
				}
				ev = append(ev, readinessEvidence{at: h.CheckedAt, code: proto.TurnErrorRateLimited, occurrence: occurrence})
			}
		case time.Since(h.CheckedAt) >= healthStale:
		case h.State == healthOK:
			ev = append(ev, readinessEvidence{at: h.CheckedAt, ok: true})
		case recovery.MissingCode(h.Error) == "":
			ev = append(ev, readinessEvidence{at: h.CheckedAt, text: h.Error})
		}
	}
	newestOf := func() *readinessEvidence {
		var n *readinessEvidence
		for i := range ev {
			if n == nil || ev[i].at.After(n.at) || ev[i].at.Equal(n.at) && n.ok && !ev[i].ok {
				n = &ev[i]
			}
		}
		return n
	}
	// The sign-in status: signed out is evidence like a turn that said so. Signed in to claude.ai only disproves
	// signed out: it is the model's evidence when nothing else is known, or when the newest says not logged in; an
	// expired token, a model the plan lacks or a rate limit that a turn met still stands.
	keyed := false
	if auth.known {
		switch {
		case auth.st.State == proto.ClaudeNotLoggedIn:
			ev = append(ev, readinessEvidence{at: auth.at, code: proto.TurnErrorNotLoggedIn})
		case auth.st.State == proto.ClaudeLoggedIn && auth.st.AuthMethod == "claude.ai":
			if n := newestOf(); n == nil || n.code == proto.TurnErrorNotLoggedIn ||
				n.code == "" && turnErrorCode(n.text) == proto.TurnErrorNotLoggedIn {
				ev = append(ev, readinessEvidence{at: auth.at, ok: true})
			}
		case auth.st.State == proto.ClaudeLoggedIn:
			keyed = true
		}
	}
	newest := newestOf()
	if newest != nil && newest.ok {
		return ReadinessStep{ID: StepModel, State: StepOK, Machine: d.ID, Launcher: launcher}, true
	}
	missingProblem := func() ReadinessStep {
		st := s.readinessStep(lang, StepModel, StepProblem, proto.CodeLauncherMissing, d.Name, launcher, "connect_model")
		st.Machine = d.ID
		return st
	}
	if st := rec.Start; st != nil && st.Machine == d.ID && st.Launcher == launcher {
		_, found := s.readinessLauncher(ctx, d.ID, launcher)
		if found != launcherThere {
			return missingProblem(), false
		}
		s.clearStart(ctx, *st)
	}
	if h, ok := s.launcherUnusable(ctx, d.ID, launcher); ok && h.Kind != errKindNotInTerminal && recovery.MissingCode(h.Error) != "" {
		return missingProblem(), false
	}
	if launcher != "claude" {
		if _, found := s.readinessLauncher(ctx, d.ID, launcher); found == launcherGone {
			return missingProblem(), false
		}
	}
	if newest != nil {
		code := newest.code
		if code == "" {
			code = turnErrorCode(newest.text)
		}
		if code != "" {
			action, alts := s.recovery.StepActions(ctx, code) // with the way back to the last known good setup
			st := s.toolSearchWords(lang, d, s.readinessStep(lang, StepModel, StepProblem, code, d.Name, launcher, action))
			if code == proto.TurnErrorRateLimited {
				st.Occurrence = newest.occurrence
				if st.Occurrence == "" {
					st.Occurrence = newest.at.UTC().Format(time.RFC3339Nano)
				}
				if hasMain && !main.UpdatedAt.IsZero() {
					if reset, ok := usagelimit.Reset(main); ok && st.Occurrence == reset.UTC().Format(time.RFC3339Nano) {
						// A newer health record can be this same turn settled. Keep the turn's identity so another turn
						// within one reset window is still a new failure; health-only evidence keeps the reset identity.
						st.Occurrence = main.UpdatedAt.UTC().Format(time.RFC3339Nano)
					}
				}
			}
			st.Machine = d.ID
			for _, alt := range alts {
				st.AltActions = append(st.AltActions, ReadinessAction{ID: alt})
			}
			if code == proto.TurnErrorNotLoggedIn {
				// The machine may already have other launchers that run the main chat (a signed-in Codex, a gateway
				// alias from ~/.zshrc): offer switching the main chat to one before steering to an API key (#4355).
				// Their sign-in state is not probed — the list is the offer. The Claude desktop app's launcher runs no
				// main chat, but an Agent started with it runs in the app on the app's own sign-in, which the CLI does
				// not share (#9366): the words say so.
				others, desktop := s.signedOutOptions(ctx, d.ID, launcher)
				if others > 0 {
					st.AltActions = append(st.AltActions, ReadinessAction{ID: "main_chat_model"})
				}
				name := d.Name
				if name == "" {
					name = i18n.T(lang, "assistant-readiness.this_computer")
				}
				st.Detail = i18n.T(lang, "assistant-readiness."+notLoggedInDetail(others > 0, desktop), i18n.Args{"machine": name})
			}
			return st, false
		}
	}
	// Never verified, or it failed in a way that does not say what is wrong: unknown, not a problem.
	st := s.readinessStep(lang, StepModel, StepUnknown, codeModelUnverified, d.Name, launcher, "test_assistant")
	st.Machine = d.ID
	if keyed && newest == nil {
		st.Detail = i18n.T(lang, "assistant-readiness.model_key_unverified_detail", i18n.Args{"machine": d.Name})
	}
	return st, false
}

// readinessFirst is the first_message step: the main conversation answered once (a main conversation was replaced:
// it did long ago), a probe check succeeded, or its one turn failed.
func (s *Service) readinessFirst(ctx context.Context, lang i18n.Lang, d Device, rec readinessRecord, v Settings,
	main proto.Session, hasMain bool) ReadinessStep {
	if rec.AnsweredAt != nil || len(v.Former) > 0 {
		return ReadinessStep{ID: StepFirstMessage, State: StepOK}
	}
	if (hasMain && answeredWell(main)) || (rec.Probe != nil && rec.Probe.Check.OK) {
		now := time.Now().UTC()
		if err := s.readinessUpdate(ctx, func(r *readinessRecord) { r.AnsweredAt = &now }); err != nil {
			s.logf("assistant: readiness: %v", err)
		}
		return ReadinessStep{ID: StepFirstMessage, State: StepOK}
	}
	if hasMain && main.TurnErrorCode != "" {
		action := "test_assistant"
		if main.TurnErrorCode == proto.TurnErrorModelFallbackUnavailable || main.TurnErrorCode == proto.TurnErrorImagesTooLarge {
			action = ""
		}
		return s.toolSearchWords(lang, d, s.readinessStep(lang, StepFirstMessage, StepProblem, main.TurnErrorCode, d.Name, "", action))
	}
	return s.readinessStep(lang, StepFirstMessage, StepTodo, codeNeverTried, d.Name, "", "test_assistant")
}

// toolSearchWords is st, when it is a tool_search_unsupported step of computer d, in the words for what d's node does
// (#10365): one that announces assistant_tool_search_fallback has resent the turn with every tool loaded and sends
// every tool to that gateway from now on, which the step says; any other (an older node, which keeps tool search on, or
// one the manager cannot ask now) keeps the plain advice to try again, which promises nothing.
func (s *Service) toolSearchWords(lang i18n.Lang, d Device, st ReadinessStep) ReadinessStep {
	if st.Code != proto.TurnErrorToolSearchUnsupported {
		return st
	}
	if nodes, ok := s.physicalDevices().(nodeAnnouncer); ok && nodes.NodeAnnounced(d.ID, nodeproto.AssistantToolSearchFallback) {
		st.Detail = i18n.T(lang, "assistant-readiness.tool_search_unsupported_fallback_detail")
	}
	return st
}

// readinessStep is a step with its code's words in lang and its action.
func (s *Service) readinessStep(lang i18n.Lang, id, state, code, machine, launcher, action string) ReadinessStep {
	args := i18n.Args{"machine": machine, "launcher": launcher}
	if machine == "" {
		args["machine"] = i18n.T(lang, "assistant-readiness.this_computer")
	}
	titleCode := code
	if id == StepModel && launcher != "" {
		switch code {
		case proto.TurnErrorNotLoggedIn, proto.TurnErrorAuthFailed, proto.TurnErrorModelRoute:
			titleCode += "_launcher"
		}
	}
	st := ReadinessStep{ID: id, State: state, Code: code, Launcher: launcher,
		Title: i18n.T(lang, "assistant-readiness."+titleCode+"_title", args), Detail: i18n.T(lang, "assistant-readiness."+code+"_detail", args)}
	if id == StepComputer || id == StepFirstMessage {
		st.Launcher = ""
	}
	if action != "" {
		st.Action = &ReadinessAction{ID: action}
	}
	return st
}

// readinessSuggestions are the first screen's example questions: while something is missing only the local ones
// (what Persona does, how to connect a model), which never reach the model.
func readinessSuggestions(lang i18n.Lang, mode string) []ReadinessSuggestion {
	t := func(key string) string { return i18n.T(lang, "assistant-readiness.suggest_"+key) }
	out := []ReadinessSuggestion{{ID: "what_can_you_do", Title: t("what_can_you_do"), Local: true}}
	if mode != ReadinessFull {
		return append(out, ReadinessSuggestion{ID: "how_to_connect_model", Title: t("how_to_connect_model"), Local: true})
	}
	return append(out,
		ReadinessSuggestion{ID: "largest_folders", Title: t("largest_folders"), Prompt: t("largest_folders_prompt")},
		ReadinessSuggestion{ID: "connect_mail", Title: t("connect_mail"), Prompt: t("connect_mail_prompt")})
}

// ---- what it asks ----

// readinessProbe runs the one-word check of the main conversation's next turn on machine (launchers.check shaped as
// that turn, readiness_probe_target.go), or answers the last one's result when it checked the same launcher and model
// there within readinessProbeReuse; one at a time. A turn that would be refused is the answer, with nothing run.
func (s *Service) readinessProbe(ctx context.Context, machine string, v Settings) *proto.LauncherCheck {
	t, err := s.readinessProbeTarget(ctx, machine, v)
	if err != nil {
		return &proto.LauncherCheck{Error: i18n.Localize(err, s.requestCtxLang(ctx))} // the message's refusal: said, not kept
	}
	if proto.IsExternalLauncher(t.launcher) {
		// An external adapter's launcher runs only through the adapter, and the node refuses to check one
		// (adapter_probe_unsupported): there is nothing to try. Said, not kept: a failure would count against a chat that
		// works, and the first message stays unanswered until it is.
		return &proto.LauncherCheck{Error: i18n.T(s.requestCtxLang(ctx), "assistant-readiness.probe_external")}
	}
	b := &s.ready
	for {
		b.mu.Lock()
		s.readinessLoadLocked(ctx)
		if p := b.rec.Probe; p != nil && p.checks(machine, t) && time.Since(p.At) < readinessProbeReuse {
			c := p.Check
			b.mu.Unlock()
			return &c
		}
		wait := b.probing
		if wait == nil {
			b.probing = make(chan struct{})
			b.mu.Unlock()
			break
		}
		b.mu.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
			return &proto.LauncherCheck{Error: ctx.Err().Error()}
		}
	}
	defer func() {
		b.mu.Lock()
		close(b.probing)
		b.probing = nil
		b.mu.Unlock()
	}()
	// The check goes on when the client stops waiting (its own time ran out, the page closed): its result is kept, and
	// a try within readinessProbeReuse gets it instead of starting another check that is cut off at the same point (#1892).
	ctx = context.WithoutCancel(ctx)
	cctx, cancel := context.WithTimeout(ctx, healthCheckTimeout)
	defer cancel()
	observed, _ := s.launcherHealth(ctx, machine, t.launcher) // the health record the check's result may update
	var res proto.LauncherCheck
	if err := s.call(cctx, machine, assistantwire.DeviceLaunchersCheck, s.launcherParams(ctx, machine, t.launcher, t.params()), &res); err != nil {
		// Not the model's answer (the machine could not be asked): said, not kept.
		return &proto.LauncherCheck{Error: i18n.Localize(err, s.requestCtxLang(ctx))}
	}
	cleanCheck(&res) // an un-updated node still sends the terminal's escapes and startup noise
	// Detached from the client, the save needs its own deadline: one the database does not answer would hold the
	// readiness lock, and every readiness request behind it, for good.
	wctx, wcancel := context.WithTimeout(ctx, historyTimeout)
	defer wcancel()
	if err := s.readinessUpdate(wctx, func(r *readinessRecord) {
		now := time.Now().UTC()
		r.Probe = &readinessProbe{Machine: machine, Launcher: t.launcher, Model: t.model, Effort: t.effort, Targeted: true, At: now, Check: res}
		if res.OK && r.AnsweredAt == nil {
			r.AnsweredAt = &now
		}
	}); err != nil {
		s.logf("assistant: readiness: %v", err)
	}
	s.readinessProbeHealth(ctx, machine, t.launcher, res, observed)
	return &res
}

// readinessProbeHealth: the main chat's check is the one a launcher health check runs, so a record of its launcher
// failing on machine takes its result (#10369). A pass clears it, as Settings › Test's does (recordTestPassed), so the
// setup card and the start detours it drives go at once; a failure of a record still in force says the launcher still
// fails now; a timeout leaves its prior record in place. Without a failing
// record nothing is kept, and a failure never starts one (Test's rule: the checks and the starts judge failures).
func (s *Service) readinessProbeHealth(ctx context.Context, machine, launcher string, res proto.LauncherCheck, observed LauncherHealth) {
	switch {
	case observed.State == "" || observed.State == healthOK:
	case res.OK:
		s.recordTestPassed(ctx, machine, launcher, res, observed)
	case observed.Unusable(time.Now()) && cmp.Or(res.Kind, classifyLauncherError(res.Error)) != errKindTimeout: // the node's class first
		s.recordHealth(ctx, machine, launcher, healthResult{kind: res.Kind, agent: res.Agent, model: res.Model, millis: res.Millis, err: res.Error,
			source: healthSourceCheck, observed: &observed})
	}
}

// What the machine's launcher list says of a launcher.
const (
	launcherUnknownHere = iota // the list could not be read
	launcherThere
	launcherGone
)

// signedOutOptions is what machine offers when launcher's Claude Code CLI is signed out: others counts its other
// launchers that can run the main chat (what Settings › Model lists for it, assistantLaunchersOf), desktop says it
// has the Claude desktop app's launcher, which starts an Agent in the app on the app's own sign-in
// (offered by nodes older than this one) but runs no main chat. Any doubt (the machine is slow to answer, the list failed) is
// zero and false: the offer is made only from a list that is there.
func (s *Service) signedOutOptions(ctx context.Context, machine, launcher string) (others int, desktop bool) {
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	picker, err := s.pickerLaunchers(cctx, machine)
	if err != nil {
		return 0, false
	}
	desktop = slices.ContainsFunc(picker, func(l proto.Launcher) bool {
		return compat.Source(l.Source) == proto.SourceClaudeDesktop
	})
	fits, err := s.assistantLaunchersOf(cctx, machine, picker)
	if err != nil {
		return 0, desktop
	}
	for _, l := range fits {
		if l.Name != launcher {
			others++
		}
	}
	return others, desktop
}

// notLoggedInDetail is the key of the not_logged_in model step's words: the CLI's sign-in to fix, and the main chat's
// other launchers to switch to and the desktop app's launcher to start Agents with when the machine has them.
func notLoggedInDetail(others, desktop bool) string {
	switch {
	case others && desktop:
		return "model_not_logged_in_switch_desktop_detail"
	case others:
		return "model_not_logged_in_switch_detail"
	case desktop:
		return "not_logged_in_desktop_detail"
	}
	return "not_logged_in_detail"
}

// readinessLauncher looks launcher up among what machine can start: the CLI it starts ("runtime" for a runtime's
// assistant launcher, whatever its agent) and whether it is there.
func (s *Service) readinessLauncher(ctx context.Context, machine, launcher string) (string, int) {
	// A managed launcher runs its CLI through personad launch, and so does a direct API provider speaking Messages
	// (Claude Code on its gateway, #2455); other direct API protocols cannot start Claude.
	if m, ok := s.managedNamed(ctx, launcher); ok && (m.Kind != "api" || messagesAPI(m.API)) {
		if s.scopeReason(m, machine) != "" {
			return "", launcherGone // out of this computer's device scope (models_launchers_scope.go): it does not run here
		}
		return m.AgentType(), launcherThere
	}
	if c, ok := s.configuredLauncher(ctx, machine, launcher); ok {
		return harnesspolicy.LauncherCLI(c), launcherThere
	}
	cctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	list, err := s.machineLaunchers(cctx, machine)
	if err != nil {
		return "", launcherUnknownHere
	}
	l, ok := launcherNamed(list, launcher)
	if !ok {
		if _, known := s.storedLaunchersKnown(ctx); !known {
			// machineLaunchers adds the managed providers from that same read: with the read failed the list only has
			// what the node found in its shell, and a missing name says nothing about a configured launcher. Refusing
			// the message as launcher_missing here would tell the user their provider was deleted when it was not.
			return "", launcherUnknownHere
		}
		return "", launcherGone
	}
	if l.Assistant {
		return "runtime", launcherThere
	}
	return l.AgentType, launcherThere
}

// launcherRunsClaude reports whether launcher on machine runs Claude Code (as opposed to Codex, Antigravity, or
// another runtime), so claude.auth_status is only asked when Claude Code is actually the active launcher.
func (s *Service) launcherRunsClaude(ctx context.Context, machine, launcher string) bool {
	if launcher == "" {
		return false
	}
	if launcher == "claude" {
		return true
	}
	agent, found := s.readinessLauncher(ctx, machine, launcher)
	if found == launcherGone {
		return false
	}
	return agent == "" || agent == "claude"
}

// askAhead starts the node's free sign-in status check when not cached, so it runs alongside any probe.
func (s *Service) askAhead(machine, launcher string) {
	s.claudeAuthStatus(context.Background(), machine, launcher, 0)
}

// claudeAuthStatus is launcher's sign-in status on machine (claude.auth_status), cached readinessAuthFresh, and
// readinessClaudeRetry when signed out or not answered (readinessAuthFresh for an old node). An expired answer that
// said nothing is answered at once while it is asked again. done false when the node did not answer within wait (the
// question goes on, and is cached).
func (s *Service) claudeAuthStatus(ctx context.Context, machine, launcher string, wait time.Duration) (claudeAuth, bool) {
	key := machine + "/" + launcher
	b := &s.ready
	b.mu.Lock()
	var stale *claudeAuth
	if a, ok := b.auth[key]; ok {
		fresh := readinessAuthFresh
		saidNothing := !a.known && !a.old ||
			a.st.State == proto.ClaudeAuthUnknown && (a.st.Reason == proto.ClaudeAuthTimeout || a.st.Reason == proto.ClaudeAuthUnreadable)
		if saidNothing || a.st.State == proto.ClaudeNotLoggedIn {
			fresh = readinessClaudeRetry
		}
		if time.Since(a.at) < fresh {
			b.mu.Unlock()
			return a, true
		}
		if saidNothing {
			// The last ask said nothing (no answer, a timeout, output with no status): asked again below, but not
			// waited for. A launcher whose status cannot be read says so again on every ask, and each ask runs the
			// login shell and Claude Code (seconds, up to claudeAuthTimeout); the readiness takes unknown as not
			// known either way. Signed out is still waited for: the user may have just signed in.
			stale = &a
		}
	}
	ch := b.authIn[key]
	if ch == nil {
		ch = make(chan struct{})
		if b.authIn == nil {
			b.authIn = map[string]chan struct{}{}
		}
		b.authIn[key] = ch
		go s.askClaudeAuth(machine, launcher, key, ch)
	}
	b.mu.Unlock()
	if stale != nil {
		return *stale, true
	}
	if wait <= 0 {
		return claudeAuth{}, false
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	select {
	case <-ch:
	case <-t.C:
		return claudeAuth{}, false
	case <-ctx.Done():
		return claudeAuth{}, false
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.auth[key], true
}

// askClaudeAuth asks machine's node whether Claude Code is signed in as launcher runs it, and keeps the answer.
func (s *Service) askClaudeAuth(machine, launcher, key string, done chan struct{}) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	a := claudeAuth{at: time.Now()}
	if err := s.call(ctx, machine, assistantwire.DeviceClaudeAuthStatus, map[string]any{"name": launcher}, &a.st); err != nil {
		// An old node has none: unknown, and not asked (or logged) again every minute.
		a.old = strings.Contains(err.Error(), "unknown method")
		if !a.old {
			s.logf("assistant: readiness: claude.auth_status on %s: %v", machine, err)
		}
	} else {
		a.known = true
	}
	b := &s.ready
	b.mu.Lock()
	if b.auth == nil {
		b.auth = map[string]claudeAuth{}
	}
	b.auth[key] = a
	delete(b.authIn, key)
	b.mu.Unlock()
	close(done)
}
