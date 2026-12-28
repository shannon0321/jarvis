package agents

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/shannon0321/jarvis/server/internal/apierr"
	"github.com/shannon0321/jarvis/server/internal/assistantwire"
	"github.com/shannon0321/jarvis/server/internal/contextpolicy"
	"github.com/shannon0321/jarvis/server/internal/identity"
	"github.com/shannon0321/jarvis/server/internal/modelcatalog"
	"github.com/shannon0321/jarvis/server/internal/prompts"
	"github.com/shannon0321/jarvis/server/internal/proto"
	"github.com/shannon0321/jarvis/server/internal/rpc"
	"github.com/shannon0321/jarvis/server/internal/textfmt"
)

// Run holds launch settings selected by the caller or resolved from an Agent preset.
type Run struct {
	ContextPolicy     *proto.ContextPolicy `json:"context_policy,omitempty"`
	TierContextPolicy *proto.ContextPolicy `json:"tier_context_policy,omitempty"`
	ContextTierModel  string               `json:"context_tier_model,omitempty"`
	Launcher          string               `json:"launcher"`
	Model             string               `json:"model,omitempty"`
	Effort            string               `json:"effort,omitempty"`
	Speed             string               `json:"speed,omitempty"`
}

// Named records which selections the caller made and whether it acts for the owner.
type Named struct{ Model, Launcher, ByMain bool }

// Apply puts the selected settings on a session.start request. Model configuration fills the remaining fields.
func (r Run) Apply(params map[string]any) {
	for k, v := range map[string]string{"launcher": r.Launcher, "model": r.Model, "effort": r.Effort, "speed": r.Speed} {
		if v != "" {
			params[k] = v
		}
	}
	if r.ContextPolicy != nil {
		params["context_policy"] = r.ContextPolicy
	}
	if r.TierContextPolicy != nil {
		params["context_tier"] = assistantwire.ModelTier{Launcher: r.Launcher, Model: r.ContextTierModel, ContextPolicy: r.TierContextPolicy}
	}
}

func (r Run) sameSelection(current Run) bool {
	policiesMatch := r.ContextPolicy.Equal(current.ContextPolicy) && r.TierContextPolicy.Equal(current.TierContextPolicy)
	r.ContextPolicy, r.TierContextPolicy, current.ContextPolicy, current.TierContextPolicy = nil, nil, nil, nil
	return policiesMatch && r == current
}

const maxPeerTitle = 60

// Start records the settings and outcome of an Agent started with a2a_create.
type Start struct {
	SpawnContract
	ContextPolicy *proto.ContextPolicy `json:"context_policy,omitempty"`
	ParentTask    string               `json:"parent_task,omitempty"`
	FanoutLimit   int                  `json:"fanout_limit,omitempty"`
	CWD           string               `json:"cwd"`
	CreateDir     bool                 `json:"create_dir,omitempty"`
	Repo          string               `json:"repo,omitempty"` // the repository it works on, for the owner's rules
	Launcher      string               `json:"launcher,omitempty"`
	ByMain        bool                 `json:"by_main,omitempty"` // Main makes the start, for the owner (a handover can give Main another session before it goes)
	Tier          string               `json:"tier,omitempty"`    // the Agent preset the caller named
	Model         string               `json:"model,omitempty"`
	Effort        string               `json:"effort,omitempty"`
	Run           Run                  `json:"run,omitzero"` // the resolved launcher and model settings
	Label         string               `json:"label,omitempty"`
	Role          string               `json:"role,omitempty"` // the derived role the Agent is born with (tool_policy's extends)
	Pending       bool                 `json:"pending"`
	// Detached: the a2a_create call stopped waiting before the start ended, so a failure is sent to its caller as a
	// notice (a2aBounce).
	Detached bool `json:"detached,omitempty"`
	// Title and Ran: the started session's title and launcher.
	Title string `json:"title,omitempty"`
	Ran   string `json:"ran,omitempty"`
	// Refusal carries structured details alongside the existing failure text.
	Refusal *startRefusal `json:"refusal,omitempty"`
}

type startRefusal struct {
	Code    string          `json:"code"`
	Details json.RawMessage `json:"details,omitempty"`
}

func (l *Start) pick() Run {
	return Run{Launcher: l.Launcher, Model: l.Model, Effort: l.Effort, ContextPolicy: l.ContextPolicy}
}

// ResolveRun uses a named preset, an explicit launcher, or the verified session's own run.
func ResolveRun(pick, tier Run, caller proto.Session) (Run, error) {
	if tier.Launcher != "" {
		if pick.Launcher != "" && pick.Launcher != tier.Launcher {
			return pick, nil
		}
		pick.Launcher = tier.Launcher
		pick.Model = cmp.Or(pick.Model, tier.Model)
		pick.Effort = cmp.Or(pick.Effort, tier.Effort)
		pick.TierContextPolicy = tier.TierContextPolicy
		if pick.TierContextPolicy != nil {
			pick.ContextTierModel = tier.Model
		}
		if pick.Model == tier.Model {
			pick.Speed = tier.Speed
		}
		return pick, nil
	}
	if pick.Launcher != "" && pick.Launcher != caller.Launcher {
		return pick, nil
	}
	if caller.SessionID == "" || a2aEnded(caller) || caller.OffLauncher || caller.Launcher == "" {
		if pick.Launcher != "" {
			return pick, nil
		}
		return Run{}, fmt.Errorf("%w: cannot determine the calling Agent's launcher; name a launcher or an active tier", errA2AInvalid)
	}
	pick.Launcher = caller.Launcher
	model := caller.Model
	if caller.RequestedModel != nil {
		model = cmp.Or(*caller.RequestedModel, model)
	}
	pick.Model = cmp.Or(pick.Model, model)
	pick.Effort = cmp.Or(pick.Effort, caller.Effort)
	return pick, nil
}

type a2aCreateArgs struct {
	ContextPolicy json.RawMessage `json:"context_policy"`
	Prompt        string          `json:"prompt"`
	Title         string          `json:"title"`
	Machine       string          `json:"machine_id"`
	CWD           string          `json:"cwd"`
	CreateDir     bool            `json:"create_dir"`
	Repo          string          `json:"repo"`
	Launcher      string          `json:"launcher"`
	Tier          string          `json:"tier"`
	Model         string          `json:"model"`
	Effort        string          `json:"effort"`
	Scope         string          `json:"scope"`
	Deliverable   string          `json:"deliverable"`
	FanoutLimit   *int            `json:"fanout_limit"`
	Role          string          `json:"role"`
	MaxTurns      json.RawMessage `json:"max_turns"` // read by nobody: sessions that listed the tool with a turn limit still send one
}

// a2aCreated is what a2a_create answers: the new peer session, which a2a_send reaches.
type a2aCreated struct {
	Ref
	InputID  string `json:"input_id,omitempty"`
	Title    string `json:"title,omitempty"`
	Launcher string `json:"launcher,omitempty"`
	Role     string `json:"role,omitempty"`
	Note     string `json:"note,omitempty"`
}

// a2aCreate stores the start of an Agent with the caller's prompt as its first message, on the caller's computer and
// in its working directory unless the call names others. A retry of the same start finds the one stored first.
func (s *Domain) a2aCreate(ctx context.Context, st Store, cfg assistantwire.A2AConfig, c Caller, args json.RawMessage) (*message, error) {
	var a a2aCreateArgs
	if err := a2aDecode(args, &a); err != nil {
		return nil, err
	}
	policy, err := contextpolicy.Decode(a.ContextPolicy)
	if err != nil {
		return nil, err
	}
	if !a2aValidText(a.Prompt) {
		return nil, fmt.Errorf("%w: give prompt, at most %d characters", errA2AInvalid, a2aMaxText)
	}
	contract, limit, err := spawnContract(a.Scope, a.Deliverable, a.FanoutLimit)
	if err != nil {
		return nil, err
	}
	if !modelcatalog.LevelWord(a.Effort) {
		return nil, fmt.Errorf("%w: effort must be a level the model lists, such as %s", errA2AInvalid, strings.Join(proto.EffortLevels, ", "))
	}
	label := strings.TrimSpace(a.Title)
	if label != "" && (!a2aValidText(label) || strings.ContainsAny(label, "\n\t") || utf8.RuneCountInString(label) > maxPeerTitle) {
		return nil, fmt.Errorf("%w: title must be one line of at most %d characters", errA2AInvalid, maxPeerTitle)
	}
	if err := s.outbound.AllowLaunch(ctx, c.Ref); err != nil {
		return nil, err
	}
	machine := textfmt.FirstNonEmpty(strings.TrimSpace(a.Machine), c.Ref.Machine)
	dev, ok := s.machines.Resolve(ctx, machine)
	if !a2aValidID(machine) || !ok || dev.ID != machine || !s.a2aMachineAllowed(ctx, cfg, machine) {
		return nil, fmt.Errorf("%w: %s is not a computer you can start Agents on (a2a_sessions with presets: true lists them)",
			errA2AUnavailable, machine)
	}
	caller, _ := s.a2aListed(ctx, c.Ref)
	cwd := strings.TrimSpace(a.CWD)
	if cwd == "" && machine == c.Ref.Machine {
		cwd = caller.Cwd
	}
	if cwd == "" {
		return nil, fmt.Errorf("%w: give cwd, the working directory on %s", errA2AInvalid, machine)
	}
	if !a2aValidText(cwd) {
		return nil, fmt.Errorf("%w: cwd", errA2AInvalid)
	}
	cwd = proto.ExpandHome(cwd, dev.Home)
	if s.visibility.PrivateLaunchPath(ctx, cwd) {
		return nil, errA2AUnavailable
	}
	if !dev.Online && !dev.Reachable {
		return nil, fmt.Errorf("%w: %s is offline", errA2AUnavailable, machine)
	}
	if err := s.validateLaunchDirectory(ctx, dev, cwd, a.CreateDir); err != nil {
		return nil, err
	}
	start := &Start{SpawnContract: contract, ContextPolicy: policy, CWD: cwd, CreateDir: a.CreateDir, Repo: strings.TrimSpace(a.Repo), Launcher: strings.TrimSpace(a.Launcher), Tier: strings.TrimSpace(a.Tier),
		Model: strings.TrimSpace(a.Model), Effort: a.Effort, Label: label, Pending: true, ByMain: s.visibility.Main(ctx, c.Ref)}
	if a.FanoutLimit != nil {
		start.FanoutLimit = limit
	}
	run, err := s.resolveRun(ctx, start, caller)
	if err != nil {
		return nil, err
	}
	start.Run = run
	if start.Role, err = s.spawnRole(ctx, c.Ref, machine, strings.TrimSpace(a.Role)); err != nil {
		return nil, err
	}
	to := Ref{Machine: machine}
	// Admission serializes the capacity check and the store.
	unlock := s.admission.Lock()
	defer unlock()
	old, keys, err := s.a2aFind(ctx, st, c, to, a.Prompt, start)
	if old != nil || err != nil {
		return old, err
	}
	start.ParentTask, err = s.admission.ParentTask(ctx, c.Ref)
	if err != nil {
		return nil, err
	}
	if err := s.CheckSpawnCapacity(ctx, c.Ref, start.ParentTask, limit, s.clock.Now()); err != nil {
		return nil, err
	}
	to.Session = s.newSessionID()
	if !s.a2aAllowed(ctx, cfg, to) {
		return nil, errA2AUnavailable
	}
	return s.a2aStore(ctx, st, c, to, a.Prompt, start, keys[0])
}

// spawnRole is the derived role a new peer of caller on machine is born with, "" for none.
func (s *Domain) spawnRole(ctx context.Context, caller Ref, machine, role string) (string, error) {
	if s.roles == nil {
		if role != "" {
			return "", fmt.Errorf("%w: this manager gives no derived roles; omit role", errA2AInvalid)
		}
		return "", nil
	}
	return s.roles.Spawn(ctx, caller, machine, role)
}

func (s *Domain) validateLaunchDirectory(ctx context.Context, dev assistantwire.Device, cwd string, createDir bool) error {
	if !proto.NodeAbs(cwd) {
		return fmt.Errorf("%w: cwd %q must be an absolute path on %s", errA2AInvalid, cwd, dev.ID)
	}
	if identity.IsAssistantDir(cwd) {
		return fmt.Errorf("%w: cannot start a peer Agent in the assistant workspace %q", errA2AInvalid, cwd)
	}
	vctx, cancel := s.clock.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	var resolved proto.Workspace
	err := s.nodes.Call(vctx, dev.ID, "workspace.resolve", map[string]any{"path": cwd, "terminal": true}, &resolved)
	if err == nil || !isA2AMissingDirErr(err) {
		// Refuse only when the computer positively reports the folder is missing; an offline/older node or
		// a check that cannot run dispatches as before.
		return nil
	}
	if !createDir {
		return fmt.Errorf("%w: %s", errA2AInvalid, apierr.English(err))
	}
	if identity.IsManagedOrReservedStartDir(cwd, dev.Home, "") {
		return fmt.Errorf("%w: cannot auto-create managed or reserved directory %q (such as worktrees, assistant, or tracks)", errA2AInvalid, cwd)
	}
	parent := proto.NodeParent(cwd)
	if parent == "" {
		return fmt.Errorf("%w: parent directory of %q does not exist on %s", errA2AInvalid, cwd, dev.ID)
	}
	var parentResolved proto.Workspace
	if perr := s.nodes.Call(vctx, dev.ID, "workspace.resolve", map[string]any{"path": parent, "terminal": true}, &parentResolved); perr != nil {
		if isA2AMissingDirErr(perr) {
			return fmt.Errorf("%w: parent directory %q does not exist on %s; create_dir only creates a single level when the parent already exists", errA2AInvalid, parent, dev.ID)
		}
		return nil
	}
	base := proto.NodeBase(cwd)
	for _, root := range []string{parentResolved.ID, parentResolved.Cwd} {
		if root != "" && base != "" && identity.IsManagedOrReservedStartDir(proto.NodeJoin(root, base), dev.Home, "") {
			return fmt.Errorf("%w: cannot auto-create managed or reserved directory %q (such as worktrees, assistant, or tracks)", errA2AInvalid, cwd)
		}
	}
	return nil
}

func isA2AMissingDirErr(err error) bool {
	if err == nil {
		return false
	}
	var re *rpc.Error
	if errors.As(err, &re) && (re.Code == proto.CodeNoFolder || re.Code == proto.CodeWorkdirGone) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no such file or directory") ||
		strings.Contains(msg, "does not exist") ||
		strings.Contains(msg, "is not a directory") ||
		strings.Contains(msg, "not a directory") ||
		strings.Contains(msg, "cannot find the path") ||
		strings.Contains(msg, "cannot find the file")
}

func (s *Domain) resolveRun(ctx context.Context, start *Start, caller proto.Session) (Run, error) {
	var tier Run
	if start.Tier != "" {
		var err error
		tier, err = s.launches.Tier(ctx, start.Tier)
		if err != nil {
			return Run{}, fmt.Errorf("%w; nothing was started", err)
		}
	}
	return ResolveRun(start.pick(), tier, caller)
}

// a2aCreateWait bounds how long a2a_create blocks waiting for the Agent to start before returning the detached
// "still starting" receipt; the background start itself keeps the full startTimeout (5 minutes).
const a2aCreateWait = 60 * time.Second

// a2aCreateResult waits for the start of m's Agent and says how it went: the new session, or why it did not start.
// When it stops waiting first, it marks the start detached, so that a failure later reaches the caller as a notice.
func (s *Domain) a2aCreateResult(ctx context.Context, st Store, m *message) (a2aCreated, error) {
	if m.Start.Pending && !m.settled() {
		s.Wake()
		wait, cancel := s.clock.WithTimeout(ctx, min(a2aCreateWait, s.startTimeout()+time.Second))
		defer cancel()
		tick, stop := s.clock.Ticker(time.Second)
		defer stop()
		for m.Start.Pending && !m.settled() && wait.Err() == nil {
			select {
			case <-wait.Done():
			case <-tick:
				latest, err := decodeMessage(st.A2AGet(wait, m.ID))
				if err != nil && wait.Err() == nil {
					return a2aCreated{}, err
				}
				if latest != nil {
					m = latest
				}
			}
		}
		if m.Start.Pending && !m.settled() {
			m = s.a2aDetach(context.WithoutCancel(ctx), st, m)
		}
	}
	if m.State == a2aFailed {
		if refusal := m.Start.Refusal; refusal != nil {
			return a2aCreated{}, &rpc.Error{Message: m.Why, Code: refusal.Code, Data: refusal.Details}
		}
		return a2aCreated{}, errors.New(m.Why)
	}
	out := a2aCreated{Ref: m.target(), InputID: a2aDeliveryID(m.ID), Title: cmp.Or(m.Start.Label, m.Start.Title),
		Launcher: textfmt.FirstNonEmpty(m.Start.Ran, m.Start.Run.Launcher, m.Start.Launcher), Role: m.Start.Role, Note: m.Why}
	if m.Start.Pending {
		out.Session = ""
		out.Note = "It is still starting. Its first message to you, or Persona's notice if it does not start, comes as a new message."
	} else if out.Note == "" {
		out.Note = "Its reply or completion notice arrives as a new message; carry on or end your turn instead of polling."
	}
	return out, nil
}

// a2aDetach marks m's pending start as no longer awaited by its caller, and returns m as it is then: settled already
// when its start ended meanwhile.
func (s *Domain) a2aDetach(ctx context.Context, st Store, m *message) *message {
	ctx, cancel := s.clock.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	for range 5 {
		latest, err := decodeMessage(st.A2AGet(ctx, m.ID))
		if err != nil || latest == nil {
			return m
		}
		if !latest.Start.Pending || latest.settled() {
			return latest
		}
		latest.Start.Detached = true
		next := s.startTimeout()
		if latest.State == a2aQueued {
			next = 8 * time.Second
		}
		if err := s.save(ctx, st, latest, next); !errors.Is(err, errA2AConflict) {
			return latest
		}
	}
	return m
}

// deliverLaunch starts the Agent of m with m's text as its first message. The start is reserved first: a start whose
// outcome is unknown stays findable by its reserved session ID and is never made a second time.
func (s *Domain) deliverLaunch(ctx context.Context, st Store, m *message) error {
	if m.State != a2aQueued {
		if s.clock.Now().Sub(m.Attempted) <= s.startTimeout() {
			return nil
		}
		// Settled here, after the caller's wait is over: a failure is sent to it as a notice.
		if sess, ok, _ := s.nodes.Session(ctx, m.TargetMachine, m.TargetSession); ok {
			return s.a2aLaunched(ctx, st, m, sess, sess.StartError != "", nil, true)
		}
		if s.clock.Now().Sub(m.Attempted) > s.startTimeout()+time.Minute {
			return s.a2aLaunched(ctx, st, m, proto.Session{}, true, nil, true) // no answer and no session: unknown
		}
		return nil
	}
	dev, ok := s.machines.Resolve(ctx, m.TargetMachine)
	if !ok || !dev.Online && !dev.Reachable {
		return s.wait(ctx, st, m, "its computer is offline; Persona starts the Agent when that computer is back")
	}
	id := a2aDeliveryID(m.ID)
	request := map[string]any{"cwd": m.Start.CWD, "client_msg_id": id}
	if m.Start.CreateDir {
		request["create_dir"] = true
	}
	run := m.Start.Run
	if run.Launcher == "" || m.Start.Tier != "" {
		caller, _ := s.a2aListed(ctx, m.source())
		current, err := s.resolveRun(ctx, m.Start, caller)
		if err != nil {
			return s.a2aLaunched(ctx, st, m, proto.Session{}, true, err, false)
		}
		if run.Launcher != "" && !run.sameSelection(current) {
			return s.a2aLaunched(ctx, st, m, proto.Session{}, true, errors.New("The active tier changed while the Agent was queued; call a2a_create again."), false)
		}
		run = current
	}
	named := Named{Model: m.Start.Model != "" || m.Start.Tier != "" && run.Model != "",
		Launcher: m.Start.Launcher != "", ByMain: m.Start.ByMain}
	if err := s.launches.Prepare(ctx, dev, run, named, request); err != nil {
		return s.a2aLaunched(ctx, st, m, proto.Session{}, true, err, false)
	}
	if request["host"] == proto.HostAgy {
		m.TargetSession = "agy-" + m.TargetSession
	}
	request["session_id"] = m.TargetSession
	launcher, _ := request["launcher"].(string)
	source := s.a2aSource(ctx, m)
	prompt := a2aText(m, source, s.a2aLaunchEntry(ctx, m.TargetMachine, launcher))
	var told func(Ref)
	if s.standing != nil {
		var rules string
		rules, told = s.standing.Brief(ctx, m.TargetMachine, m.Start.CWD, m.Start.Repo, m.Start.Label, m.Text)
		prompt = prompts.WithConversationRole(prompt, rules)
	}
	request["prompt"] = prompt
	request["message_source"] = source
	m.State, m.Attempted = a2aSending, s.clock.Now().UTC()
	if err := s.save(ctx, st, m, s.startTimeout()+time.Second); err != nil {
		return err
	}
	msgID, machine, target := m.ID, m.TargetMachine, m.target()
	go func() {
		ctx, cancel := s.clock.WithTimeout(s.runContext(), s.startTimeout())
		defer cancel()
		var out struct{ Session proto.Session }
		err := s.nodes.Call(ctx, machine, assistantwire.DeviceSessionStart, request, &out)
		definite := err != nil && !s.launches.StartUnknown(err)
		if told != nil && !definite {
			told(target)
		}
		if out.Session.SessionID == "" && !definite {
			return // unknown: the worker settles it from the computer's session list
		}
		keep, stop := s.clock.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
		defer stop()
		latest, readErr := decodeMessage(st.A2AGet(keep, msgID))
		if readErr == nil && latest != nil && latest.Start.Pending && !latest.settled() {
			if err := s.a2aLaunched(keep, st, latest, out.Session, definite, err, false); err != nil {
				s.logf("A2A launch %s: %v", msgID, err)
			}
		}
		s.Wake()
	}()
	return nil
}

// a2aNotStarted is why a launch did not start: the node's or the manager's refusal, or the error its launcher stopped
// with, so that the caller can start it another way. Only a start whose outcome is unknown says that Persona could
// not confirm it.
func a2aNotStarted(why string) string {
	if why = textfmt.OneLine(why); why == "" {
		return "Persona could not confirm the Agent started."
	}
	return "The Agent did not start: " + textfmt.Clip(why, 1000)
}

// a2aLaunched records the session or failure (a nil cause is possible when discovering the outcome later). A failure
// reaches the caller as a notice when it stopped waiting (Start.Detached) or the outcome came late (after its wait
// ended for sure); a caller still waiting reads it in its answer. A save that meets a change made meanwhile (a caller
// detaching) reads the message again and records the same outcome.
func (s *Domain) a2aLaunched(ctx context.Context, st Store, m *message, session proto.Session, failed bool, cause error, late bool) error {
	var why string
	var refusal *startRefusal
	if failed {
		why = session.StartError
		if cause != nil {
			why = cause.Error()
		}
		why = a2aNotStarted(why)
		if code, details := contextpolicy.ErrorDetails(cause); code != "" {
			refusal = &startRefusal{Code: code, Details: details}
		}
	}
	for range 5 {
		m.Start.Pending = false
		m.Start.Refusal = refusal
		var err error
		switch {
		case failed && (late || m.Start.Detached):
			err = s.fail(ctx, st, m, why)
		case failed:
			m.State, m.Why = a2aFailed, why
			err = s.save(ctx, st, m, 0)
		default:
			m.TargetSession = session.SessionID
			m.Start.Title, m.Start.Ran = session.Title, session.Launcher
			m.State, m.Why = a2aDelivered, ""
			if session.StartError == "" && s.watchOpening != nil && !s.alreadyReplied(m.target(), m.source(), m.Created) {
				if watchErr := s.watchOpening(ctx, m.ID, m.source(), m.target()); watchErr != nil {
					s.logf("A2A opening watch %s: %v", m.ID, watchErr)
					m.Why = "completion watch registration failed"
				}
			}
			err = s.save(ctx, st, m, 0)
		}
		if !errors.Is(err, errA2AConflict) {
			if err == nil && !failed && s.launchConfirmed != nil {
				s.launchConfirmed(ctx, m.TargetMachine, session)
			}
			return err
		}
		latest, readErr := decodeMessage(st.A2AGet(ctx, m.ID))
		if readErr != nil || latest == nil || latest.Start == nil || !latest.Start.Pending || latest.settled() {
			return readErr
		}
		m = latest
	}
	return errA2AConflict
}

// a2aComputer is an online confirmed computer a2a_create can target, with its launchers and presets.
type a2aComputer struct {
	Machine   string   `json:"machine_id"`
	Name      string   `json:"name,omitempty"`
	Online    bool     `json:"online"`
	Launchers []string `json:"launchers,omitempty"`
	Presets   []Preset `json:"presets,omitempty"`
	// Unread: the computer is online but its launcher list could not be read this time.
	Unread bool `json:"presets_unread,omitempty"`
}

// a2aComputers lists launch targets, including the caller's computer, with the launchers caller may start on.
func (s *Domain) a2aComputers(ctx context.Context, cfg assistantwire.A2AConfig, caller Ref, machine string) []a2aComputer {
	byMain := s.visibility.Main(ctx, caller)
	out := []a2aComputer{}
	var online []assistantwire.Device
	for _, d := range s.machines.List(ctx) {
		if (machine == "" || d.ID == machine) && (d.Online || d.Reachable) && s.a2aMachineAllowed(ctx, cfg, d.ID) {
			online = append(online, d)
		}
	}
	out = make([]a2aComputer, len(online))
	ctx, cancel := s.clock.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	var wg sync.WaitGroup
	for i, d := range online {
		wg.Go(func() {
			r := s.launches.Presets(ctx, d.ID, byMain)
			out[i] = a2aComputer{Machine: d.ID, Name: d.Name, Online: true,
				Launchers: r.Launchers, Presets: r.Presets, Unread: r.Err != nil}
		})
	}
	wg.Wait()
	return out
}

type Preset struct {
	Name        string `json:"name"`
	Launcher    string `json:"launcher"`
	Model       string `json:"model,omitempty"`
	Effort      string `json:"effort,omitempty"`
	Speed       string `json:"speed,omitempty"`
	Description string `json:"description,omitempty"`
	// Unavailable: the launcher's latest check says it does not work right now (for example a usage limit with a
	// reset still ahead); absent check results leave it false, so an unchecked preset is offered.
	Unavailable bool `json:"unavailable,omitempty"`
}

// PresetList holds a computer's discovered launchers and presets or its listing error.
type PresetList struct {
	Launchers []string
	Presets   []Preset
	Err       error
}
